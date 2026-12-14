package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SecretsFileSuffix 环境敏感凭据独立文件后缀（workspaces/<env>.secrets.json）
const SecretsFileSuffix = ".secrets.json"

// ServerSecret 单台服务器的敏感凭据（仅存本地 secrets.json，不随主配置导出或入 Git）
type ServerSecret struct {
	Password   string `json:"password,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// EnvSecrets 单个环境的敏感凭据集合（workspaces/<env>.secrets.json）
type EnvSecrets struct {
	Version   int                     `json:"version"`
	Servers   map[string]ServerSecret `json:"servers,omitempty"`
	Variables map[string]string       `json:"variables,omitempty"`
}

// SecretsPathForEnvFile 根据环境主配置文件路径推导对应的 secrets.json 路径
func SecretsPathForEnvFile(envFilePath string) string {
	ext := filepath.Ext(envFilePath)
	if strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(envFilePath, ext) + SecretsFileSuffix
	}
	return envFilePath + SecretsFileSuffix
}

// GetSecretsPath 获取指定环境的敏感凭据文件安全路径
func GetSecretsPath(wsDir, id string) (string, error) {
	envPath, err := GetEnvPath(wsDir, id)
	if err != nil {
		return "", err
	}
	return SecretsPathForEnvFile(envPath), nil
}

// LoadSecretsFile 读取指定路径的 secrets.json；若文件不存在则返回空结构且无错误
func LoadSecretsFile(secretsPath string) (*EnvSecrets, error) {
	data, err := os.ReadFile(secretsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return &EnvSecrets{
				Version:   1,
				Servers:   map[string]ServerSecret{},
				Variables: map[string]string{},
			}, nil
		}
		return nil, fmt.Errorf("读取凭据文件 %q 失败: %w", secretsPath, err)
	}
	var sec EnvSecrets
	if err := json.Unmarshal(data, &sec); err != nil {
		return nil, fmt.Errorf("解析凭据文件 %q 失败: %w", secretsPath, err)
	}
	if sec.Version == 0 {
		sec.Version = 1
	}
	if sec.Servers == nil {
		sec.Servers = map[string]ServerSecret{}
	}
	if sec.Variables == nil {
		sec.Variables = map[string]string{}
	}
	return &sec, nil
}

// SaveSecretsAtomic 以 0600 权限通过临时文件原子写入 secrets.json
func SaveSecretsAtomic(secretsPath string, sec *EnvSecrets) error {
	if sec == nil {
		sec = &EnvSecrets{Version: 1}
	}
	if sec.Version == 0 {
		sec.Version = 1
	}
	return writeJSONAtomicWithPerm(secretsPath, ".secrets-*.tmp", sec, 0600)
}

// HasAnySecret 判断 EnvSecrets 是否包含任意非空敏感值
func (s *EnvSecrets) HasAnySecret() bool {
	if s == nil {
		return false
	}
	for _, sv := range s.Servers {
		if sv.Password != "" || sv.Passphrase != "" {
			return true
		}
	}
	for _, v := range s.Variables {
		if v != "" {
			return true
		}
	}
	return false
}

// EnsureWorkspacesGitignore 确保 workspaces 目录下的 .gitignore 忽略敏感凭据与锁文件
func EnsureWorkspacesGitignore(wsDir string) {
	wsDir = strings.TrimSpace(wsDir)
	if wsDir == "" {
		return
	}
	ignorePath := filepath.Join(wsDir, ".gitignore")
	required := []string{
		"*.secrets.json",
		"*.lock",
		".snapshots/",
	}
	existing := ""
	if data, err := os.ReadFile(ignorePath); err == nil {
		existing = string(data)
	}
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	have := make(map[string]bool, len(lines))
	for _, line := range lines {
		have[strings.TrimSpace(line)] = true
	}
	var toAdd []string
	for _, item := range required {
		if !have[item] {
			toAdd = append(toAdd, item)
		}
	}
	if len(toAdd) == 0 {
		return
	}
	var sb strings.Builder
	sb.WriteString(existing)
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		sb.WriteString("\n")
	}
	if existing == "" {
		sb.WriteString("# EasyDeploy 自动生成：防止敏感凭据与运行时文件误提交至 Git\n")
	}
	for _, item := range toAdd {
		sb.WriteString(item)
		sb.WriteString("\n")
	}
	_ = os.WriteFile(ignorePath, []byte(sb.String()), 0644)
}

var likelySecretKeywords = []string{
	"PASS", "PWD", "SECRET", "TOKEN", "KEY", "CREDENTIAL", "AUTH", "PRIVATE",
}

// IsLikelySecretKey 根据环境变量名启发式判断是否可能为敏感变量（用于 UI 辅助提醒）
func IsLikelySecretKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	for _, kw := range likelySecretKeywords {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	return false
}

// SecretRedactor 运行时敏感信息脱敏器（用于在日志与预检预览中屏蔽真实密码与密钥变量值）
type SecretRedactor struct {
	replacer *strings.Replacer
}

// NewSecretRedactor 构造敏感值脱敏器（按长度降序替换，忽略长度 < 4 的过短串以防误伤正常日志）
func NewSecretRedactor(values []string) *SecretRedactor {
	seen := make(map[string]bool, len(values))
	cleaned := make([]string, 0, len(values))
	for _, v := range values {
		if len(v) < 4 || strings.TrimSpace(v) == "" || v == SecretMask {
			continue
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		cleaned = append(cleaned, v)
	}
	if len(cleaned) == 0 {
		return &SecretRedactor{}
	}
	sort.Slice(cleaned, func(i, j int) bool {
		if len(cleaned[i]) != len(cleaned[j]) {
			return len(cleaned[i]) > len(cleaned[j])
		}
		return cleaned[i] < cleaned[j]
	})
	pairs := make([]string, 0, len(cleaned)*2)
	for _, v := range cleaned {
		pairs = append(pairs, v, SecretMask)
	}
	return &SecretRedactor{replacer: strings.NewReplacer(pairs...)}
}

// Redact 将文本中出现的敏感凭据值替换为 SecretMask
func (r *SecretRedactor) Redact(text string) string {
	if r == nil || r.replacer == nil || text == "" {
		return text
	}
	return r.replacer.Replace(text)
}

// CollectSecretValues 从环境配置中提取所有需要运行时脱敏的敏感明文值
func CollectSecretValues(cfg *EnvConfig) []string {
	if cfg == nil {
		return nil
	}
	vals := make([]string, 0, len(cfg.Servers)*2+len(cfg.SecretVarKeys))
	for _, sv := range cfg.Servers {
		if sv.Password != "" {
			vals = append(vals, sv.Password)
		}
		if sv.Passphrase != "" {
			vals = append(vals, sv.Passphrase)
		}
	}
	for _, k := range cfg.SecretVarKeys {
		if v := cfg.Variables[k]; v != "" {
			vals = append(vals, v)
		}
	}
	return vals
}
