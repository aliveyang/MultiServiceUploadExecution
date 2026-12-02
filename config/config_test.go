package config

import (
	"path/filepath"
	"testing"
)

func TestValidateAndNormalizeAllowsEmptyEnv(t *testing.T) {
	cfg := DefaultEnvConfig("test", "测试环境", EnvLevelTest)
	if err := ValidateAndNormalize(cfg); err != nil {
		t.Fatalf("expected empty env to be valid, got error: %v", err)
	}
	if cfg.Version != CurrentConfigVersion {
		t.Fatalf("expected version %d, got %d", CurrentConfigVersion, cfg.Version)
	}
}

func TestIsDangerousRemotePath(t *testing.T) {
	dangerous := []string{
		"", " ", "/", "/*", "/root", "/root/", "/etc", "/bin", "/usr", "/home",
		"/var", "/opt", ".", "..", "../etc", "a/../../etc", `\etc`,
	}
	for _, p := range dangerous {
		if !IsDangerousRemotePath(p) {
			t.Errorf("expected %q to be dangerous", p)
		}
	}

	safe := []string{"/opt/ifrs9/app", "/var/www/ifrs9v4", "/home/deploy/services", "app/dist"}
	for _, p := range safe {
		if IsDangerousRemotePath(p) {
			t.Errorf("expected %q to be safe", p)
		}
	}
}

func TestValidateBlocksDangerousUploadCleanOrBackup(t *testing.T) {
	cfg := DefaultEnvConfig("prod", "生产", EnvLevelProd)
	cfg.Tasks = []TaskConfig{
		{
			ID:   "t1",
			Name: "web",
			Steps: []StepConfig{
				{ID: "s1", Type: StepUpload, LocalPath: "dist", RemotePath: "/etc", BackupRemote: true},
			},
		},
	}
	if err := ValidateAndNormalize(cfg); err == nil {
		t.Fatal("expected dangerous path /etc with BackupRemote=true to be rejected")
	}

	cfg.Tasks[0].Steps[0].BackupRemote = false
	cfg.Tasks[0].Steps[0].CleanRemote = true
	cfg.Tasks[0].Steps[0].RemotePath = "../../root"
	if err := ValidateAndNormalize(cfg); err == nil {
		t.Fatal("expected dangerous escape path ../../root with CleanRemote=true to be rejected")
	}
}

func TestMaskMergeExportAndExpandEnv(t *testing.T) {
	t.Setenv("TEST_SSH_PASS", "real-secret-from-env")
	t.Setenv("TEST_KEY_PATH", "/tmp/id_ed25519")

	orig := DefaultEnvConfig("test", "测试", EnvLevelTest)
	orig.Servers = []ServerConfig{
		{
			ID:             "srv-1",
			Name:           "测试机1",
			Host:           "192.168.1.10",
			Port:           22,
			Username:       "root",
			AuthType:       "password",
			Password:       "${TEST_SSH_PASS}",
			PrivateKeyPath: "${TEST_KEY_PATH}",
			Passphrase:     "pp-123",
		},
	}

	masked := MaskConfig(orig)
	if masked.Servers[0].Password != SecretMask || masked.Servers[0].Passphrase != SecretMask {
		t.Fatalf("expected secrets to be masked, got pass=%q pp=%q", masked.Servers[0].Password, masked.Servers[0].Passphrase)
	}
	if orig.Servers[0].Password != "${TEST_SSH_PASS}" {
		t.Fatal("MaskConfig mutated original config")
	}

	// 回传掩码时保留原值（含 ${ENV}）；未匹配原记录的掩码必须清空防字面 ****** 落盘
	masked.Servers[0].Note = "updated"
	masked.Servers = append(masked.Servers, ServerConfig{ID: "srv-new", Host: "10.0.0.99", Username: "root", Password: SecretMask, Passphrase: SecretMask})
	merged := MergePreservingSecrets(orig, masked)
	if merged.Servers[0].Password != "${TEST_SSH_PASS}" || merged.Servers[0].Passphrase != "pp-123" {
		t.Fatalf("expected secrets to be preserved, got pass=%q pp=%q", merged.Servers[0].Password, merged.Servers[0].Passphrase)
	}
	if merged.Servers[1].Password != "" || merged.Servers[1].Passphrase != "" {
		t.Fatalf("expected unmatched server mask to be cleared, got pass=%q pp=%q", merged.Servers[1].Password, merged.Servers[1].Passphrase)
	}

	// 导出配置必须彻底剥离密码/口令
	exported := SanitizeForExport(orig)
	if exported.Servers[0].Password != "" || exported.Servers[0].Passphrase != "" {
		t.Fatalf("expected exported config secrets to be cleared, got pass=%q pp=%q", exported.Servers[0].Password, exported.Servers[0].Passphrase)
	}

	// 环境变量展开
	expanded := ExpandEnvVariables(orig)
	if expanded.Servers[0].Password != "real-secret-from-env" || expanded.Servers[0].PrivateKeyPath != "/tmp/id_ed25519" {
		t.Fatalf("unexpected expanded values: pass=%q key=%q", expanded.Servers[0].Password, expanded.Servers[0].PrivateKeyPath)
	}
}

func TestSaveAndLoadRawEnvConfig(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "test.json")

	cfg := DefaultEnvConfig("test", "测试环境", EnvLevelTest)
	cfg.Servers = []ServerConfig{
		{ID: "s1", Name: "应用机", Host: "10.0.0.1", Username: "app", Password: "pwd"},
	}
	cfg.Tasks = []TaskConfig{
		{
			ID:        "t1",
			Name:      "ifrs9-app",
			Category:  CategoryJava,
			WorkDir:   `D:\code\ifrs9\ifrs9-app`,
			ServerIDs: []string{"s1"},
			Steps: []StepConfig{
				{ID: "st1", Type: StepLocalCmd, Command: "mvn clean package -DskipTests"},
				{ID: "st2", Type: StepUpload, LocalPath: "target/*.jar", RemotePath: "/opt/ifrs9/app/", BackupRemote: true},
				{ID: "st3", Type: StepHealthCheck, CheckMode: "tcp", CheckPort: 8080},
			},
		},
	}

	if err := SaveEnvConfig(filePath, cfg); err != nil {
		t.Fatalf("SaveEnvConfig failed: %v", err)
	}

	loaded, err := LoadRawEnvConfig(filePath)
	if err != nil {
		t.Fatalf("LoadRawEnvConfig failed: %v", err)
	}
	if len(loaded.Tasks) != 1 || len(loaded.Tasks[0].Steps) != 3 {
		t.Fatalf("unexpected loaded tasks/steps: %+v", loaded.Tasks)
	}
	if loaded.Servers[0].Port != 22 || loaded.Tasks[0].Steps[2].TimeoutSec != 60 {
		t.Fatalf("expected default port 22 and timeout 60, got port=%d timeout=%d", loaded.Servers[0].Port, loaded.Tasks[0].Steps[2].TimeoutSec)
	}
}
