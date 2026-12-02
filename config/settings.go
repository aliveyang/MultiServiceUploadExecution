package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SettingsFileName 运行时设置文件名（存放于工作空间根目录）
const SettingsFileName = "settings.json"

// 运行时设置默认值
const (
	DefaultMaxWorkers = 10
	DefaultListenAddr = "127.0.0.1:8080"
	DefaultTheme      = "light"
)

// Settings 控制台运行时设置（settings.json）
// 安全红线：监听地址默认值恒为本地回环 127.0.0.1:8080，修改仅落盘、需重启进程生效
type Settings struct {
	MaxWorkers      int    `json:"maxWorkers,omitempty"`
	ListenAddr      string `json:"listenAddr,omitempty"`
	AutoOpenBrowser *bool  `json:"autoOpen,omitempty"`
	ActiveEnv       string `json:"activeEnv,omitempty"`
	Theme           string `json:"theme,omitempty"` // light | dark
}

// SettingsPath 解析 settings.json 路径
func SettingsPath(wsDir string) string {
	wsDir = ResolveWorkspaceDir(wsDir)
	return filepath.Join(wsDir, SettingsFileName)
}

// LoadSettings 读取运行时设置；文件不存在或字段缺省时返回带默认值的配置
func LoadSettings(wsDir string) (*Settings, error) {
	st := &Settings{
		MaxWorkers: DefaultMaxWorkers,
		Theme:      DefaultTheme,
	}

	data, err := os.ReadFile(SettingsPath(wsDir))
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, fmt.Errorf("读取设置文件失败: %w", err)
	}

	var loaded Settings
	if err := json.Unmarshal(data, &loaded); err != nil {
		return st, fmt.Errorf("解析设置文件失败: %w", err)
	}

	if loaded.MaxWorkers > 0 {
		st.MaxWorkers = loaded.MaxWorkers
	}
	if addr := strings.TrimSpace(loaded.ListenAddr); addr != "" {
		st.ListenAddr = addr
	}
	if loaded.AutoOpenBrowser != nil {
		st.AutoOpenBrowser = loaded.AutoOpenBrowser
	}
	if envID := strings.TrimSpace(loaded.ActiveEnv); IsValidEnvID(envID) {
		st.ActiveEnv = envID
	}
	if t := strings.ToLower(strings.TrimSpace(loaded.Theme)); t == "light" || t == "dark" {
		st.Theme = t
	}
	return st, nil
}

// SaveSettings 校验并保存运行时设置到 settings.json
func SaveSettings(wsDir string, st *Settings) error {
	if st == nil {
		return fmt.Errorf("设置对象不能为空")
	}
	if err := st.Validate(); err != nil {
		return err
	}

	wsDir = ResolveWorkspaceDir(wsDir)
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		return fmt.Errorf("创建设置目录失败: %w", err)
	}

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化设置失败: %w", err)
	}

	if err := os.WriteFile(SettingsPath(wsDir), data, 0644); err != nil {
		return fmt.Errorf("写入设置文件失败: %w", err)
	}
	return nil
}

// Validate 校验设置字段合法性
func (st *Settings) Validate() error {
	if st.MaxWorkers < 0 || st.MaxWorkers > 200 {
		return fmt.Errorf("maxWorkers 必须介于 0 到 200 之间（0 表示默认 10），当前为 %d", st.MaxWorkers)
	}
	if addr := strings.TrimSpace(st.ListenAddr); addr != "" {
		_, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("listenAddr 必须符合 host:port 格式，当前为 %q", st.ListenAddr)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return fmt.Errorf("listenAddr 端口号非法，当前为 %q", portStr)
		}
	}
	if t := strings.TrimSpace(st.Theme); t != "" && t != "light" && t != "dark" {
		return fmt.Errorf("theme 仅支持 light 或 dark，当前为 %q", st.Theme)
	}
	return nil
}
