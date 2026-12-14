package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultEnvID 默认环境标识
	DefaultEnvID = "default"
	// DefaultWorkspaceDir 环境配置存储目录
	DefaultWorkspaceDir = "workspaces"
)

var (
	// envIDPattern 仅允许字母数字开头，含字母、数字、短横线、下划线，长度 1~48，防止路径穿透
	envIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)

	// reservedEnvIDs 保留文件名，禁止作为环境 ID
	reservedEnvIDs = map[string]bool{
		"settings":  true,
		"templates": true,
	}
)

// EnvSummary 环境摘要信息（用于环境列表展示）
type EnvSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Level       string `json:"level"` // dev | test | prod
	Description string `json:"description,omitempty"`
	ServerCount int    `json:"serverCount"`
	TaskCount   int    `json:"taskCount"`
	UpdatedAt   int64  `json:"updatedAt"`
	IsDefault   bool   `json:"isDefault"`
}

// IsValidEnvID 校验环境 ID 是否合法安全
func IsValidEnvID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if reservedEnvIDs[strings.ToLower(id)] {
		return false
	}
	return envIDPattern.MatchString(id)
}

// ResolveWorkspaceDir 解析工作空间目录路径
func ResolveWorkspaceDir(dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		return DefaultWorkspaceDir
	}
	return d
}

// GetEnvPath 获取指定环境配置文件的安全路径
func GetEnvPath(wsDir, id string) (string, error) {
	wsDir = ResolveWorkspaceDir(wsDir)
	id = strings.TrimSpace(id)
	if id == "" {
		id = DefaultEnvID
	}
	if !IsValidEnvID(id) {
		return "", fmt.Errorf("非法的环境标识 %q（仅允许字母数字开头，含字母、数字、短横线或下划线）", id)
	}
	return filepath.Join(wsDir, id+".json"), nil
}

// EnsureWorkspaceDir 确保环境目录存在；若目录下无任何环境文件，自动创建默认测试环境 default.json
func EnsureWorkspaceDir(wsDir string) error {
	wsDir = ResolveWorkspaceDir(wsDir)
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		return fmt.Errorf("创建环境目录 %q 失败: %w", wsDir, err)
	}

	envs, err := ListEnvs(wsDir)
	if err != nil {
		return err
	}
	if len(envs) > 0 {
		return nil
	}

	defaultPath := filepath.Join(wsDir, DefaultEnvID+".json")
	cfg := DefaultEnvConfig(DefaultEnvID, "测试环境", EnvLevelTest)
	return SaveEnvConfig(defaultPath, cfg)
}

// ListEnvs 列出工作空间目录下全部环境摘要，default 置顶，其余按 ID 字母序
func ListEnvs(wsDir string) ([]EnvSummary, error) {
	wsDir = ResolveWorkspaceDir(wsDir)
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []EnvSummary{}, nil
		}
		return nil, fmt.Errorf("读取环境目录失败: %w", err)
	}

	list := make([]EnvSummary, 0)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.EqualFold(name, SettingsFileName) || strings.EqualFold(name, TemplatesFileName) || strings.HasSuffix(strings.ToLower(name), SecretsFileSuffix) {
			continue
		}
		if strings.ToLower(filepath.Ext(name)) != ".json" {
			continue
		}
		id := strings.TrimSuffix(name, filepath.Ext(name))
		if !IsValidEnvID(id) {
			continue
		}

		p := filepath.Join(wsDir, name)
		cfg, loadErr := LoadRawEnvConfig(p)
		var summary EnvSummary
		if loadErr == nil && cfg != nil {
			summary = EnvSummary{
				ID:          id,
				Name:        cfg.Meta.Name,
				Level:       cfg.Meta.Level,
				Description: cfg.Meta.Description,
				ServerCount: len(cfg.Servers),
				TaskCount:   len(cfg.Tasks),
				UpdatedAt:   cfg.Meta.UpdatedAt,
				IsDefault:   id == DefaultEnvID,
			}
		} else {
			var mod int64
			if fi, err := entry.Info(); err == nil {
				mod = fi.ModTime().UnixMilli()
			} else {
				mod = time.Now().UnixMilli()
			}
			summary = EnvSummary{
				ID:        id,
				Name:      id,
				Level:     EnvLevelTest,
				UpdatedAt: mod,
				IsDefault: id == DefaultEnvID,
			}
		}
		list = append(list, summary)
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].IsDefault {
			return true
		}
		if list[j].IsDefault {
			return false
		}
		return strings.ToLower(list[i].ID) < strings.ToLower(list[j].ID)
	})
	return list, nil
}

// CreateEnv 创建或从已有环境克隆一个新环境（支持可选清空服务器以便快速切换目标机器）
func CreateEnv(wsDir, id, name, level, cloneFromID string, clearServers bool) (*EnvConfig, error) {
	wsDir = ResolveWorkspaceDir(wsDir)
	id = strings.TrimSpace(id)
	if !IsValidEnvID(id) {
		return nil, fmt.Errorf("非法的环境标识 %q（仅允许字母数字开头，含字母、数字、短横线、下划线）", id)
	}

	targetPath, err := GetEnvPath(wsDir, id)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(targetPath); err == nil {
		return nil, fmt.Errorf("环境 %q 已存在", id)
	}

	var cfg *EnvConfig
	if fromID := strings.TrimSpace(cloneFromID); fromID != "" {
		fromPath, err := GetEnvPath(wsDir, fromID)
		if err != nil {
			return nil, fmt.Errorf("源环境标识无效: %w", err)
		}
		src, err := LoadRawEnvConfig(fromPath)
		if err != nil {
			return nil, fmt.Errorf("读取源环境 %q 失败: %w", fromID, err)
		}
		cfg = cloneEnvConfig(src)
		if clearServers {
			cfg.Servers = []ServerConfig{}
			for i := range cfg.Tasks {
				cfg.Tasks[i].ServerIDs = []string{}
			}
		}
		if strings.TrimSpace(name) != "" {
			cfg.Meta.Name = strings.TrimSpace(name)
		} else {
			cfg.Meta.Name = id
		}
		if isValidEnvLevel(level) {
			cfg.Meta.Level = strings.ToLower(strings.TrimSpace(level))
		}
	} else {
		cfg = DefaultEnvConfig(id, name, level)
	}

	if err := SaveEnvConfig(targetPath, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// DeleteEnv 删除指定环境（禁止删除最后一个环境，保护用户不陷入无环境状态）
func DeleteEnv(wsDir, id string) error {
	wsDir = ResolveWorkspaceDir(wsDir)
	p, err := GetEnvPath(wsDir, id)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("环境 %q 不存在", id)
		}
		return err
	}

	envs, err := ListEnvs(wsDir)
	if err != nil {
		return err
	}
	if len(envs) <= 1 {
		return fmt.Errorf("至少需保留一个环境，不能删除最后一个环境")
	}

	if err := os.Remove(p); err != nil {
		return fmt.Errorf("删除环境文件失败: %w", err)
	}
	_ = os.Remove(SecretsPathForEnvFile(p))
	return nil
}
