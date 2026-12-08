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
	DefaultMaxWorkers   = 10
	DefaultMaxPerServer = 1
	DefaultListenAddr   = "127.0.0.1:8080"
	DefaultTheme        = "light"
)

// Settings 控制台运行时设置（settings.json）
// 安全红线：监听地址仅允许本地回环地址（默认 127.0.0.1:8080），修改仅落盘、需重启进程生效
type Settings struct {
	MaxWorkers      int    `json:"maxWorkers,omitempty"`
	MaxPerServer    *int   `json:"maxPerServer,omitempty"`
	ListenAddr      string `json:"listenAddr,omitempty"`
	AutoOpenBrowser *bool  `json:"autoOpen,omitempty"`
	ActiveEnv       string `json:"activeEnv,omitempty"`
	Theme           string `json:"theme,omitempty"` // light | dark
	WorkspaceRoot   string `json:"workspaceRoot,omitempty"`
	DesktopNotify   *bool  `json:"desktopNotify,omitempty"`
}

// EffectiveDesktopNotify 返回是否启用发布完成桌面通知（默认 true）
func (st *Settings) EffectiveDesktopNotify() bool {
	return st == nil || st.DesktopNotify == nil || *st.DesktopNotify
}

func intPtr(v int) *int {
	return &v
}

// EffectiveMaxPerServer 返回生效的单机最大并发数（默认 1，0 表示不限）
func (st *Settings) EffectiveMaxPerServer() int {
	if st == nil || st.MaxPerServer == nil {
		return DefaultMaxPerServer
	}
	if *st.MaxPerServer < 0 {
		return DefaultMaxPerServer
	}
	return *st.MaxPerServer
}

// SettingsPath 解析 settings.json 路径
func SettingsPath(wsDir string) string {
	wsDir = ResolveWorkspaceDir(wsDir)
	return filepath.Join(wsDir, SettingsFileName)
}

// LoadSettings 读取运行时设置；文件不存在或字段缺省时返回带默认值的配置
func LoadSettings(wsDir string) (*Settings, error) {
	st := &Settings{
		MaxWorkers:   DefaultMaxWorkers,
		MaxPerServer: intPtr(DefaultMaxPerServer),
		Theme:        DefaultTheme,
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
	if loaded.MaxPerServer != nil && *loaded.MaxPerServer >= 0 {
		st.MaxPerServer = intPtr(*loaded.MaxPerServer)
	}
	if addr := strings.TrimSpace(loaded.ListenAddr); addr != "" {
		if host, _, splitErr := net.SplitHostPort(addr); splitErr == nil && isLoopbackHost(host) {
			st.ListenAddr = addr
		}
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
	st.WorkspaceRoot = strings.TrimSpace(loaded.WorkspaceRoot)
	if loaded.DesktopNotify != nil {
		v := *loaded.DesktopNotify
		st.DesktopNotify = &v
	}
	return st, nil
}

// SaveSettings 校验并通过临时文件原子写入运行时设置到 settings.json
func SaveSettings(wsDir string, st *Settings) error {
	if st == nil {
		return fmt.Errorf("设置对象不能为空")
	}
	if err := st.Validate(); err != nil {
		return err
	}
	return writeJSONAtomic(SettingsPath(wsDir), ".settings-*.tmp", st)
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Validate 校验设置字段合法性
func (st *Settings) Validate() error {
	if st.MaxWorkers < 0 || st.MaxWorkers > 200 {
		return fmt.Errorf("maxWorkers 必须介于 0 到 200 之间（0 表示默认 10），当前为 %d", st.MaxWorkers)
	}
	if st.MaxPerServer != nil && (*st.MaxPerServer < 0 || *st.MaxPerServer > 50) {
		return fmt.Errorf("maxPerServer 必须介于 0 到 50 之间（0 表示不限），当前为 %d", *st.MaxPerServer)
	}
	if addr := strings.TrimSpace(st.ListenAddr); addr != "" {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("listenAddr 必须符合 host:port 格式，当前为 %q", st.ListenAddr)
		}
		if !isLoopbackHost(host) {
			return fmt.Errorf("安全限制：listenAddr 仅允许本地回环地址（127.0.0.1 / localhost / [::1]），当前为 %q", st.ListenAddr)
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
