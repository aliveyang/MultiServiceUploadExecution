package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsIsolationAndAutoMigration(t *testing.T) {
	wsDir := t.TempDir()
	envPath := filepath.Join(wsDir, "prod.json")

	// 1. 模拟旧版主配置包含明文密码与敏感环境变量
	legacyJSON := `{
  "version": 2,
  "meta": { "name": "生产环境", "level": "prod" },
  "variables": {
    "APP_ENV": "prod",
    "DB_PASSWORD": "super-secret-db-pass"
  },
  "secretVarKeys": ["DB_PASSWORD"],
  "servers": [
    {
      "id": "s1",
      "name": "主节点",
      "host": "10.0.0.10",
      "port": 22,
      "username": "root",
      "authType": "password",
      "password": "root-plain-password"
    }
  ],
  "tasks": []
}`
	if err := os.WriteFile(envPath, []byte(legacyJSON), 0644); err != nil {
		t.Fatalf("写入旧配置失败: %v", err)
	}

	// 2. LoadRawEnvConfig 应自动合并并静默迁移到 prod.secrets.json
	cfg, err := LoadRawEnvConfig(envPath)
	if err != nil {
		t.Fatalf("LoadRawEnvConfig 失败: %v", err)
	}
	if cfg.Servers[0].Password != "root-plain-password" {
		t.Fatalf("期望读取到密码，实际: %q", cfg.Servers[0].Password)
	}
	if cfg.Variables["DB_PASSWORD"] != "super-secret-db-pass" {
		t.Fatalf("期望读取到敏感变量，实际: %q", cfg.Variables["DB_PASSWORD"])
	}

	// 3. 验证主配置文件已无明文凭据，且 secrets.json 已生成
	rawMain, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("读取迁移后主配置失败: %v", err)
	}
	if strings.Contains(string(rawMain), "root-plain-password") || strings.Contains(string(rawMain), "super-secret-db-pass") {
		t.Fatalf("主配置仍包含明文凭据:\n%s", string(rawMain))
	}

	secPath := SecretsPathForEnvFile(envPath)
	rawSec, err := os.ReadFile(secPath)
	if err != nil {
		t.Fatalf("未生成 secrets.json: %v", err)
	}
	if !strings.Contains(string(rawSec), "root-plain-password") || !strings.Contains(string(rawSec), "super-secret-db-pass") {
		t.Fatalf("secrets.json 缺少迁移后的凭据:\n%s", string(rawSec))
	}

	// 4. 验证 .gitignore 已自动生成并包含 *.secrets.json
	gi, err := os.ReadFile(filepath.Join(wsDir, ".gitignore"))
	if err != nil || !strings.Contains(string(gi), "*.secrets.json") {
		t.Fatalf("期望自动生成 .gitignore 包含 *.secrets.json，实际 err=%v content=%q", err, string(gi))
	}

	// 5. 验证 ListEnvs 不会把 secrets.json 误识别为环境
	envs, err := ListEnvs(wsDir)
	if err != nil {
		t.Fatalf("ListEnvs 失败: %v", err)
	}
	if len(envs) != 1 || envs[0].ID != "prod" {
		t.Fatalf("ListEnvs 异常: %+v", envs)
	}
}

func TestMaskSanitizeMergeAndRedactorForSecretVars(t *testing.T) {
	orig := &EnvConfig{
		Version: CurrentConfigVersion,
		Meta:    EnvMeta{Name: "测试", Level: EnvLevelTest},
		Variables: map[string]string{
			"PUBLIC_HOST": "api.internal",
			"DB_PASS":     "p@ssw0rd_999",
		},
		SecretVarKeys: []string{"DB_PASS"},
		Servers: []ServerConfig{
			{ID: "s1", Name: "N1", Host: "127.0.0.1", Port: 22, Username: "root", Password: "ssh-password-123"},
		},
	}

	masked := MaskConfig(orig)
	if masked.Variables["DB_PASS"] != SecretMask {
		t.Fatalf("MaskConfig 未脱敏敏感变量: %q", masked.Variables["DB_PASS"])
	}
	if masked.Variables["PUBLIC_HOST"] != "api.internal" {
		t.Fatalf("MaskConfig 误伤普通变量: %q", masked.Variables["PUBLIC_HOST"])
	}

	exported := SanitizeForExport(orig)
	if exported.Variables["DB_PASS"] != "" {
		t.Fatalf("SanitizeForExport 未清空敏感变量: %q", exported.Variables["DB_PASS"])
	}
	if _, exists := exported.Variables["DB_PASS"]; !exists {
		t.Fatalf("SanitizeForExport 应保留敏感变量键名占位")
	}

	// 前端提交掩码应保留原值
	incoming := MaskConfig(orig)
	incoming.Variables["PUBLIC_HOST"] = "api2.internal"
	merged := MergePreservingSecrets(orig, incoming)
	if merged.Variables["DB_PASS"] != "p@ssw0rd_999" {
		t.Fatalf("MergePreservingSecrets 未保留原敏感变量值: %q", merged.Variables["DB_PASS"])
	}

	// 运行时日志脱敏
	redactor := NewSecretRedactor(CollectSecretValues(orig))
	out := redactor.Redact("connecting with ssh-password-123 and db=p@ssw0rd_999 ok")
	if strings.Contains(out, "ssh-password-123") || strings.Contains(out, "p@ssw0rd_999") {
		t.Fatalf("SecretRedactor 未脱敏敏感值: %q", out)
	}
	if !strings.Contains(out, SecretMask) {
		t.Fatalf("期望包含脱敏掩码: %q", out)
	}
}
