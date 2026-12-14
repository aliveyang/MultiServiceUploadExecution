package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SecretMask 敏感凭据脱敏掩码占位符
const SecretMask = "******"

// CurrentConfigVersion 当前 v2 配置文件版本号
const CurrentConfigVersion = 2

// 环境安全等级常量
const (
	EnvLevelDev  = "dev"
	EnvLevelTest = "test"
	EnvLevelProd = "prod"
)

// 积木步骤类型常量（仅 4 种直觉积木 + 引擎内部回滚恢复步骤）
const (
	StepLocalCmd        = "local_cmd"
	StepUpload          = "upload"
	StepRemoteCmd       = "remote_cmd"
	StepHealthCheck     = "health_check"
	StepRollbackRestore = "rollback_restore"
)

// 多机发布策略常量
const (
	StrategyParallel = "parallel"
	StrategyRolling  = "rolling"
	StrategyCanary   = "canary"
)

// 文件传输模式常量
const (
	TransferSFTP        = "sftp"
	TransferArchive     = "archive"
	TransferIncremental = "incremental"
)

// 任务分类常量
const (
	CategoryJava   = "java"
	CategoryWeb    = "web"
	CategoryDocker = "docker"
	CategoryScript = "script"
)

// EnvMeta 环境元信息
type EnvMeta struct {
	Name        string `json:"name"`
	Level       string `json:"level"`                 // dev | test | prod
	Description string `json:"description,omitempty"` // 可选说明
	UpdatedAt   int64  `json:"updatedAt,omitempty"`   // 毫秒时间戳
}

// ServerConfig 统一服务器池条目
type ServerConfig struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	Host               string        `json:"host"`
	Port               int           `json:"port"`
	Username           string        `json:"username"`
	AuthType           string        `json:"authType,omitempty"` // password | key
	Password           string        `json:"password,omitempty"`
	PrivateKeyPath     string        `json:"privateKeyPath,omitempty"`
	Passphrase         string        `json:"passphrase,omitempty"`
	ConnectTimeout     int           `json:"connectTimeout,omitempty"`     // 秒，默认 15
	HostKeyFingerprint string        `json:"hostKeyFingerprint,omitempty"` // 可选 SHA256:...
	JumpServerID       string        `json:"jumpServerId,omitempty"`       // 可选跳板机服务器 ID
	Note               string        `json:"note,omitempty"`
	JumpServer         *ServerConfig `json:"-"` // 运行时展开后的跳板机配置链（不持久化）
}

// StepConfig 自由积木步骤定义
type StepConfig struct {
	ID      string `json:"id"`
	Type    string `json:"type"` // local_cmd | upload | remote_cmd | health_check
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled,omitempty"` // 缺省 true

	// local_cmd 字段
	WorkDir string `json:"workDir,omitempty"`
	Command string `json:"command,omitempty"` // local_cmd 与 remote_cmd 共用
	RunOnce *bool  `json:"runOnce,omitempty"` // local_cmd 多服务器时是否只在本机执行一次（默认 true）

	// upload 字段
	LocalPath          string   `json:"localPath,omitempty"`
	RemotePath         string   `json:"remotePath,omitempty"`
	Exclude            []string `json:"exclude,omitempty"`
	CleanRemote        bool     `json:"cleanRemote,omitempty"`
	BackupRemote       bool     `json:"backupRemote,omitempty"`
	BackupKeep         int      `json:"backupKeep,omitempty"`       // 保留最近 N 份备份（0 表示不自动清理）
	TransferMode       string   `json:"transferMode,omitempty"`     // sftp | archive | incremental
	UploadTimeoutSec   int      `json:"uploadTimeoutSec,omitempty"` // 上传/回滚步骤总超时（秒，默认 1800）
	StallTimeoutSec    int      `json:"stallTimeoutSec,omitempty"`  // 上传零进展停滞超时（秒，默认 90）
	VerifyHash         bool     `json:"verifyHash,omitempty"`       // 增量模式是否启用远端 sha256 校验防时钟偏差
	RollbackBackupPath string   `json:"-"`                          // 内部回滚步骤使用的远端备份路径

	// remote_cmd 失败兜底与环境加载配置
	OnFailCommand string `json:"onFailCommand,omitempty"`
	LoadProfile   *bool  `json:"loadProfile,omitempty"`  // 缺省 true：远端命令执行前自动加载 profile 环境
	RollbackHook  bool   `json:"rollbackHook,omitempty"` // 显式标记参与回滚后置执行（remote_cmd / health_check）

	// health_check 字段
	CheckMode   string `json:"checkMode,omitempty"`   // tcp | http
	CheckPort   int    `json:"checkPort,omitempty"`   // tcp 模式目标端口
	CheckURL    string `json:"checkURL,omitempty"`    // http 模式检查地址
	TimeoutSec  int    `json:"timeoutSec,omitempty"`  // 默认 60 (health_check) / 600 (local_cmd) / 300 (remote_cmd)
	IntervalSec int    `json:"intervalSec,omitempty"` // 默认 2
}

// IsEnabled 返回步骤是否启用（缺省为 true）
func (s *StepConfig) IsEnabled() bool {
	return s.Enabled == nil || *s.Enabled
}

// IsRunOnce 返回本地命令在多服务器任务中是否仅在本机执行一次（缺省为 true）
func (s *StepConfig) IsRunOnce() bool {
	return s.RunOnce == nil || *s.RunOnce
}

// IsLoadProfile 返回远端命令执行前是否自动加载登录环境（缺省为 true）
func (s *StepConfig) IsLoadProfile() bool {
	return s.LoadProfile == nil || *s.LoadProfile
}

// 日志流采集模式常量
const (
	LogModeFile    = "file"
	LogModeSystemd = "systemd"
	LogModeDocker  = "docker"
)

// LogSourceConfig 服务关联的实时日志源配置
type LogSourceConfig struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Mode   string `json:"mode"`            // file | systemd | docker
	Target string `json:"target"`          // 文件路径 / systemd unit / docker 容器名
	Lines  int    `json:"lines,omitempty"` // 初始回溯行数（默认 200）
}

// TaskOpsConfig 任务挂载的服务运维画像（与发布任务共享服务器/变量/健康探活上下文）
type TaskOpsConfig struct {
	LogSources     []LogSourceConfig `json:"logSources,omitempty"`
	StatusCommand  string            `json:"statusCommand,omitempty"`
	StartCommand   string            `json:"startCommand,omitempty"`
	StopCommand    string            `json:"stopCommand,omitempty"`
	RestartCommand string            `json:"restartCommand,omitempty"`
}

// TaskConfig 发布任务（可绑定多台目标服务器，包含有序积木步骤流与可选运维画像）
type TaskConfig struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Description    string         `json:"description,omitempty"`
	Category       string         `json:"category,omitempty"` // java | web | docker | script
	Tags           []string       `json:"tags,omitempty"`
	DeployStrategy string         `json:"deployStrategy,omitempty"` // parallel | rolling | canary
	WorkDir        string         `json:"workDir,omitempty"`        // 任务默认本地工作目录
	ServerIDs      []string       `json:"serverIds"`
	Steps          []StepConfig   `json:"steps"`
	Ops            *TaskOpsConfig `json:"ops,omitempty"`
}

// PresetStage 组合内的执行波次（波次间串行，波次内并行）
type PresetStage struct {
	Name    string   `json:"name"`
	TaskIDs []string `json:"taskIds"`
}

// PresetConfig 常用发布组合
type PresetConfig struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Stages []PresetStage `json:"stages"`
}

// EnvConfig 单个环境的完整配置（workspaces/<env>.json）
type EnvConfig struct {
	Version       int               `json:"version"`
	Revision      int64             `json:"revision,omitempty"` // 乐观锁递增版本号，防多标签页静默覆盖
	Meta          EnvMeta           `json:"meta"`
	Variables     map[string]string `json:"variables,omitempty"`
	SecretVarKeys []string          `json:"secretVarKeys,omitempty"` // 标记为敏感的环境变量键名（值独立存于 secrets.json）
	Servers       []ServerConfig    `json:"servers"`
	Tasks         []TaskConfig      `json:"tasks"`
	Presets       []PresetConfig    `json:"presets,omitempty"`
}

// SecretVarKeySet 返回敏感环境变量键名集合
func (c *EnvConfig) SecretVarKeySet() map[string]bool {
	set := make(map[string]bool, len(c.SecretVarKeys))
	for _, k := range c.SecretVarKeys {
		k = strings.TrimSpace(k)
		if k != "" {
			set[k] = true
		}
	}
	return set
}

// FindServer 按 ID 查找服务器
func (c *EnvConfig) FindServer(id string) *ServerConfig {
	for i := range c.Servers {
		if c.Servers[i].ID == id {
			return &c.Servers[i]
		}
	}
	return nil
}

// FindTask 按 ID 查找发布任务
func (c *EnvConfig) FindTask(id string) *TaskConfig {
	for i := range c.Tasks {
		if c.Tasks[i].ID == id {
			return &c.Tasks[i]
		}
	}
	return nil
}

// FindPreset 按 ID 查找常用组合
func (c *EnvConfig) FindPreset(id string) *PresetConfig {
	for i := range c.Presets {
		if c.Presets[i].ID == id {
			return &c.Presets[i]
		}
	}
	return nil
}

// DefaultEnvConfig 构造干净的默认环境配置（允许 0 服务器与 0 任务）
func DefaultEnvConfig(id, name, level string) *EnvConfig {
	if strings.TrimSpace(name) == "" {
		name = id
		if name == "" {
			name = "测试环境"
		}
	}
	if !isValidEnvLevel(level) {
		level = EnvLevelTest
	}
	return &EnvConfig{
		Version: CurrentConfigVersion,
		Meta: EnvMeta{
			Name:      name,
			Level:     level,
			UpdatedAt: time.Now().UnixMilli(),
		},
		Servers: []ServerConfig{},
		Tasks:   []TaskConfig{},
		Presets: []PresetConfig{},
	}
}

func isValidEnvLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case EnvLevelDev, EnvLevelTest, EnvLevelProd:
		return true
	default:
		return false
	}
}

// NormalizeDeployStrategy 校验并规范化多机发布策略（空字符串表示遵循任务/默认并发）
func NormalizeDeployStrategy(s string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(s))
	switch norm {
	case "", StrategyParallel, StrategyRolling, StrategyCanary:
		return norm, true
	default:
		return norm, false
	}
}

// DangerousRemotePaths 远端禁止执行递归清理或重命名备份的高危系统根路径
var DangerousRemotePaths = map[string]bool{
	"/": true, "/*": true, "/bin": true, "/boot": true,
	"/dev": true, "/etc": true, "/home": true, "/lib": true,
	"/lib64": true, "/opt": true, "/proc": true, "/root": true,
	"/sbin": true, "/sys": true, "/usr": true, "/var": true,
}

// IsDangerousRemotePath 检查远端路径是否属于高危系统目录或向上逃逸路径（强制使用 POSIX 规范路径）
func IsDangerousRemotePath(remotePath string) bool {
	p := strings.TrimSpace(remotePath)
	if p == "" {
		return true
	}
	p = strings.ReplaceAll(p, "\\", "/")
	clean := path.Clean(p)
	if clean == "." || clean == "/" || clean == "/*" || DangerousRemotePaths[clean] {
		return true
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return true
	}
	return false
}

// ValidateAndNormalize 校验并规范化 v2 环境配置（允许空白环境 0 服务器/0 任务）
func ValidateAndNormalize(cfg *EnvConfig) error {
	if cfg == nil {
		return fmt.Errorf("配置不能为空")
	}
	cfg.Version = CurrentConfigVersion

	cfg.Meta.Name = strings.TrimSpace(cfg.Meta.Name)
	if cfg.Meta.Name == "" {
		cfg.Meta.Name = "未命名环境"
	}
	lvl := strings.ToLower(strings.TrimSpace(cfg.Meta.Level))
	if !isValidEnvLevel(lvl) {
		lvl = EnvLevelTest
	}
	cfg.Meta.Level = lvl

	if cfg.Servers == nil {
		cfg.Servers = []ServerConfig{}
	}
	if cfg.Tasks == nil {
		cfg.Tasks = []TaskConfig{}
	}
	if cfg.Presets == nil {
		cfg.Presets = []PresetConfig{}
	}
	if len(cfg.Variables) > 0 {
		cleanVars := make(map[string]string, len(cfg.Variables))
		for k, v := range cfg.Variables {
			tk := strings.TrimSpace(k)
			if tk != "" {
				cleanVars[tk] = v
			}
		}
		if len(cleanVars) > 0 {
			cfg.Variables = cleanVars
		} else {
			cfg.Variables = nil
		}
	}
	if len(cfg.SecretVarKeys) > 0 {
		seenSecret := make(map[string]bool, len(cfg.SecretVarKeys))
		cleanSecretKeys := make([]string, 0, len(cfg.SecretVarKeys))
		for _, k := range cfg.SecretVarKeys {
			tk := strings.TrimSpace(k)
			if tk == "" || seenSecret[tk] {
				continue
			}
			seenSecret[tk] = true
			cleanSecretKeys = append(cleanSecretKeys, tk)
		}
		sort.Strings(cleanSecretKeys)
		if len(cleanSecretKeys) > 0 {
			cfg.SecretVarKeys = cleanSecretKeys
		} else {
			cfg.SecretVarKeys = nil
		}
	}

	if err := validateServers(cfg.Servers); err != nil {
		return err
	}
	if err := validateTasks(cfg.Tasks); err != nil {
		return err
	}
	return validatePresets(cfg.Presets)
}

func validateServers(servers []ServerConfig) error {
	srvIDs := make(map[string]bool)
	for i := range servers {
		sv := &servers[i]
		sv.ID = strings.TrimSpace(sv.ID)
		if sv.ID == "" {
			sv.ID = fmt.Sprintf("srv-%d", i+1)
		}
		if srvIDs[sv.ID] {
			return fmt.Errorf("服务器 ID 重复：%q", sv.ID)
		}
		srvIDs[sv.ID] = true

		sv.Host = strings.TrimSpace(sv.Host)
		sv.Name = strings.TrimSpace(sv.Name)
		if sv.Name == "" {
			sv.Name = sv.Host
		}
		if sv.Host == "" {
			return fmt.Errorf("服务器 %q：主机地址不能为空", sv.Name)
		}
		if sv.Port <= 0 || sv.Port > 65535 {
			sv.Port = 22
		}
		sv.Username = strings.TrimSpace(sv.Username)
		if sv.Username == "" {
			return fmt.Errorf("服务器 %q：登录用户名不能为空", sv.Name)
		}
		if sv.ConnectTimeout <= 0 {
			sv.ConnectTimeout = 15
		}

		sv.AuthType = strings.ToLower(strings.TrimSpace(sv.AuthType))
		if sv.AuthType == "" {
			if strings.TrimSpace(sv.PrivateKeyPath) != "" {
				sv.AuthType = "key"
			} else {
				sv.AuthType = "password"
			}
		}
		if sv.AuthType != "password" && sv.AuthType != "key" {
			return fmt.Errorf("服务器 %q：不支持的认证方式 %q", sv.Name, sv.AuthType)
		}
		sv.JumpServerID = strings.TrimSpace(sv.JumpServerID)
	}
	jumpMap := make(map[string]string, len(servers))
	nameMap := make(map[string]string, len(servers))
	for _, sv := range servers {
		jumpMap[sv.ID] = sv.JumpServerID
		nameMap[sv.ID] = sv.Name
	}
	for _, sv := range servers {
		if sv.JumpServerID == "" {
			continue
		}
		if sv.JumpServerID == sv.ID {
			return fmt.Errorf("服务器 %q：跳板机不能指向自身", sv.Name)
		}
		if _, ok := jumpMap[sv.JumpServerID]; !ok {
			return fmt.Errorf("服务器 %q：跳板机 %q 不存在", sv.Name, sv.JumpServerID)
		}
		seen := map[string]bool{sv.ID: true}
		cur := sv.JumpServerID
		hops := 0
		for cur != "" {
			if seen[cur] {
				return fmt.Errorf("服务器 %q：跳板机配置存在循环引用", sv.Name)
			}
			seen[cur] = true
			hops++
			if hops > 3 {
				return fmt.Errorf("服务器 %q：跳板机链路不能超过 3 跳", sv.Name)
			}
			next, ok := jumpMap[cur]
			if !ok && cur != "" {
				return fmt.Errorf("服务器 %q：跳板机链路中的 %q 不存在", nameMap[sv.ID], cur)
			}
			cur = next
		}
	}
	return nil
}

func validateTasks(tasks []TaskConfig) error {
	taskIDs := make(map[string]bool)
	for i := range tasks {
		t := &tasks[i]
		t.ID = strings.TrimSpace(t.ID)
		if t.ID == "" {
			t.ID = fmt.Sprintf("task-%d", i+1)
		}
		if taskIDs[t.ID] {
			return fmt.Errorf("发布任务 ID 重复：%q", t.ID)
		}
		taskIDs[t.ID] = true

		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" {
			t.Name = fmt.Sprintf("任务-%d", i+1)
		}
		t.Category = normalizeCategory(t.Category)
		normStrategy, ok := NormalizeDeployStrategy(t.DeployStrategy)
		if !ok {
			return fmt.Errorf("发布任务 %q：不支持的发布策略 %q", t.Name, t.DeployStrategy)
		}
		t.DeployStrategy = normStrategy
		if len(t.Tags) > 0 {
			seenTag := make(map[string]bool, len(t.Tags))
			cleanTags := make([]string, 0, len(t.Tags))
			for _, tag := range t.Tags {
				tag = strings.TrimSpace(tag)
				if tag != "" && !seenTag[tag] {
					seenTag[tag] = true
					cleanTags = append(cleanTags, tag)
				}
			}
			t.Tags = cleanTags
		}
		if t.ServerIDs == nil {
			t.ServerIDs = []string{}
		}
		if t.Steps == nil {
			t.Steps = []StepConfig{}
		}
		if err := validateSteps(t.Name, t.Steps); err != nil {
			return err
		}
	}
	return nil
}

func validateSteps(taskName string, steps []StepConfig) error {
	stepIDs := make(map[string]bool)
	for j := range steps {
		st := &steps[j]
		st.ID = strings.TrimSpace(st.ID)
		if st.ID == "" {
			st.ID = fmt.Sprintf("step-%d", j+1)
		}
		if stepIDs[st.ID] {
			return fmt.Errorf("任务 %q 中步骤 ID 重复：%q", taskName, st.ID)
		}
		stepIDs[st.ID] = true

		st.Type = strings.TrimSpace(st.Type)
		switch st.Type {
		case StepLocalCmd:
			if strings.TrimSpace(st.Name) == "" {
				st.Name = "本地命令"
			}
			if st.TimeoutSec < 0 {
				st.TimeoutSec = 0
			}
		case StepUpload:
			if strings.TrimSpace(st.Name) == "" {
				st.Name = "上传文件"
			}
			if st.BackupKeep < 0 {
				st.BackupKeep = 0
			}
			st.TransferMode = strings.ToLower(strings.TrimSpace(st.TransferMode))
			switch st.TransferMode {
			case "", TransferSFTP, TransferArchive, TransferIncremental:
			default:
				return fmt.Errorf("任务 %q 步骤 %q：不支持的传输模式 %q", taskName, st.Name, st.TransferMode)
			}
			if (st.CleanRemote || st.BackupRemote) && strings.TrimSpace(st.RemotePath) != "" && IsDangerousRemotePath(st.RemotePath) {
				return fmt.Errorf("任务 %q 步骤 %q：禁止对高危系统路径 %q 执行清理或重命名备份", taskName, st.Name, st.RemotePath)
			}
		case StepRemoteCmd:
			if strings.TrimSpace(st.Name) == "" {
				st.Name = "远端命令"
			}
			if st.TimeoutSec < 0 {
				st.TimeoutSec = 0
			}
		case StepHealthCheck:
			if strings.TrimSpace(st.Name) == "" {
				st.Name = "健康检查"
			}
			st.CheckMode = strings.ToLower(strings.TrimSpace(st.CheckMode))
			if st.CheckMode == "" {
				if strings.TrimSpace(st.CheckURL) != "" {
					st.CheckMode = "http"
				} else {
					st.CheckMode = "tcp"
				}
			}
			if st.CheckMode != "tcp" && st.CheckMode != "http" {
				return fmt.Errorf("任务 %q 步骤 %q：不支持的健康检查模式 %q", taskName, st.Name, st.CheckMode)
			}
			if st.TimeoutSec <= 0 {
				st.TimeoutSec = 60
			}
			if st.IntervalSec <= 0 {
				st.IntervalSec = 2
			}
		default:
			return fmt.Errorf("任务 %q：未知的步骤类型 %q", taskName, st.Type)
		}
	}
	return nil
}

func validatePresets(presets []PresetConfig) error {
	presetIDs := make(map[string]bool)
	for i := range presets {
		p := &presets[i]
		p.ID = strings.TrimSpace(p.ID)
		if p.ID == "" {
			p.ID = fmt.Sprintf("preset-%d", i+1)
		}
		if presetIDs[p.ID] {
			return fmt.Errorf("组合 ID 重复：%q", p.ID)
		}
		presetIDs[p.ID] = true
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			p.Name = p.ID
		}
	}
	return nil
}

func normalizeCategory(cat string) string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case CategoryJava, CategoryWeb, CategoryDocker, CategoryScript:
		return strings.ToLower(strings.TrimSpace(cat))
	default:
		return CategoryScript
	}
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// cloneEnvConfig 确定性手写深拷贝 EnvConfig，避免依赖 JSON 往返失败回退原指针
func cloneEnvConfig(cfg *EnvConfig) *EnvConfig {
	if cfg == nil {
		return nil
	}
	cp := &EnvConfig{
		Version:  cfg.Version,
		Revision: cfg.Revision,
		Meta:     cfg.Meta,
		Servers:  make([]ServerConfig, len(cfg.Servers)),
		Tasks:    make([]TaskConfig, len(cfg.Tasks)),
		Presets:  make([]PresetConfig, len(cfg.Presets)),
	}
	if cfg.Variables != nil {
		cp.Variables = make(map[string]string, len(cfg.Variables))
		for k, v := range cfg.Variables {
			cp.Variables[k] = v
		}
	}
	if cfg.SecretVarKeys != nil {
		cp.SecretVarKeys = make([]string, len(cfg.SecretVarKeys))
		copy(cp.SecretVarKeys, cfg.SecretVarKeys)
	}
	copy(cp.Servers, cfg.Servers)
	for i := range cp.Servers {
		cp.Servers[i].JumpServer = nil
	}
	for i := range cfg.Tasks {
		srcT := cfg.Tasks[i]
		dstT := srcT
		if srcT.Tags != nil {
			dstT.Tags = make([]string, len(srcT.Tags))
			copy(dstT.Tags, srcT.Tags)
		}
		if srcT.ServerIDs != nil {
			dstT.ServerIDs = make([]string, len(srcT.ServerIDs))
			copy(dstT.ServerIDs, srcT.ServerIDs)
		}
		if srcT.Steps != nil {
			dstT.Steps = make([]StepConfig, len(srcT.Steps))
			for j := range srcT.Steps {
				srcSt := srcT.Steps[j]
				dstSt := srcSt
				dstSt.Enabled = cloneBoolPtr(srcSt.Enabled)
				dstSt.RunOnce = cloneBoolPtr(srcSt.RunOnce)
				dstSt.LoadProfile = cloneBoolPtr(srcSt.LoadProfile)
				if srcSt.Exclude != nil {
					dstSt.Exclude = make([]string, len(srcSt.Exclude))
					copy(dstSt.Exclude, srcSt.Exclude)
				}
				dstT.Steps[j] = dstSt
			}
		}
		if srcT.Ops != nil {
			opsCp := *srcT.Ops
			if srcT.Ops.LogSources != nil {
				opsCp.LogSources = make([]LogSourceConfig, len(srcT.Ops.LogSources))
				copy(opsCp.LogSources, srcT.Ops.LogSources)
			}
			dstT.Ops = &opsCp
		}
		cp.Tasks[i] = dstT
	}
	for i := range cfg.Presets {
		srcP := cfg.Presets[i]
		dstP := srcP
		if srcP.Stages != nil {
			dstP.Stages = make([]PresetStage, len(srcP.Stages))
			for j := range srcP.Stages {
				srcStage := srcP.Stages[j]
				dstStage := srcStage
				if srcStage.TaskIDs != nil {
					dstStage.TaskIDs = make([]string, len(srcStage.TaskIDs))
					copy(dstStage.TaskIDs, srcStage.TaskIDs)
				}
				dstP.Stages[j] = dstStage
			}
		}
		cp.Presets[i] = dstP
	}
	return cp
}

// ExpandEnvVariables 返回展开凭据中 ${ENV_VAR} 占位符并解析跳板机链后的深拷贝副本
func ExpandEnvVariables(cfg *EnvConfig) *EnvConfig {
	if cfg == nil {
		return nil
	}
	cp := cloneEnvConfig(cfg)
	for i := range cp.Servers {
		sv := &cp.Servers[i]
		sv.Password = expandEnv(sv.Password)
		sv.Passphrase = expandEnv(sv.Passphrase)
		sv.PrivateKeyPath = expandEnv(sv.PrivateKeyPath)
	}
	for _, k := range cp.SecretVarKeys {
		if v, ok := cp.Variables[k]; ok && v != "" {
			cp.Variables[k] = expandEnv(v)
		}
	}
	ResolveJumpServers(cp)
	return cp
}

// ResolveJumpServers 为环境配置中的所有服务器解析并填充运行时跳板机链（最多 3 跳防环）
func ResolveJumpServers(cfg *EnvConfig) {
	if cfg == nil || len(cfg.Servers) == 0 {
		return
	}
	pool := make([]ServerConfig, len(cfg.Servers))
	copy(pool, cfg.Servers)
	for i := range pool {
		pool[i].JumpServer = nil
	}
	for i := range cfg.Servers {
		cfg.Servers[i] = ResolveServerJumpChain(cfg.Servers[i], pool)
	}
}

// ResolveServerJumpChain 为目标服务器构建独立的跳板机链副本（最多 3 跳防环）
func ResolveServerJumpChain(target ServerConfig, pool []ServerConfig) ServerConfig {
	poolMap := make(map[string]ServerConfig, len(pool))
	for _, s := range pool {
		s.JumpServer = nil
		poolMap[s.ID] = s
	}
	target.JumpServer = nil
	visited := map[string]bool{}
	if target.ID != "" {
		visited[target.ID] = true
	}

	var build func(jumpID string, depth int) *ServerConfig
	build = func(jumpID string, depth int) *ServerConfig {
		jumpID = strings.TrimSpace(jumpID)
		if jumpID == "" || depth > 3 || visited[jumpID] {
			return nil
		}
		srv, ok := poolMap[jumpID]
		if !ok {
			return nil
		}
		visited[jumpID] = true
		cp := srv
		cp.JumpServer = build(cp.JumpServerID, depth+1)
		return &cp
	}

	target.JumpServer = build(target.JumpServerID, 1)
	return target
}

var envPlaceholderPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandEnv(val string) string {
	if !strings.Contains(val, "${") {
		return val
	}
	return envPlaceholderPattern.ReplaceAllStringFunc(val, func(match string) string {
		name := match[2 : len(match)-1]
		return os.Getenv(name)
	})
}

// MaskConfig 返回脱敏后的配置深拷贝副本，将非空密码、私钥口令与敏感环境变量值替换为 SecretMask
func MaskConfig(cfg *EnvConfig) *EnvConfig {
	if cfg == nil {
		return nil
	}
	cp := cloneEnvConfig(cfg)
	for i := range cp.Servers {
		sv := &cp.Servers[i]
		if sv.Password != "" {
			sv.Password = SecretMask
		}
		if sv.Passphrase != "" {
			sv.Passphrase = SecretMask
		}
	}
	for _, k := range cp.SecretVarKeys {
		if v, ok := cp.Variables[k]; ok && v != "" {
			cp.Variables[k] = SecretMask
		}
	}
	return cp
}

// SanitizeForExport 返回彻底剥离敏感凭据的导出副本（保留服务器地址、任务编排与敏感变量键名，清空密码/口令/敏感变量值）
func SanitizeForExport(cfg *EnvConfig) *EnvConfig {
	if cfg == nil {
		return nil
	}
	cp := cloneEnvConfig(cfg)
	for i := range cp.Servers {
		cp.Servers[i].Password = ""
		cp.Servers[i].Passphrase = ""
	}
	for _, k := range cp.SecretVarKeys {
		if _, ok := cp.Variables[k]; ok {
			cp.Variables[k] = ""
		}
	}
	return cp
}

// MergePreservingSecrets 合并前端提交配置与原磁盘配置：
// 当 incoming 的密码/口令或敏感环境变量值为 SecretMask 时，保留 orig 中对应的真实值（包含 ${ENV} 占位符）
func MergePreservingSecrets(orig, incoming *EnvConfig) *EnvConfig {
	if incoming == nil {
		return nil
	}
	if orig == nil {
		return incoming
	}
	origMap := make(map[string]*ServerConfig, len(orig.Servers))
	for i := range orig.Servers {
		origMap[orig.Servers[i].ID] = &orig.Servers[i]
	}
	for i := range incoming.Servers {
		sv := &incoming.Servers[i]
		if o, ok := origMap[sv.ID]; ok {
			if sv.Password == SecretMask {
				sv.Password = o.Password
			}
			if sv.Passphrase == SecretMask {
				sv.Passphrase = o.Passphrase
			}
		} else {
			if sv.Password == SecretMask {
				sv.Password = ""
			}
			if sv.Passphrase == SecretMask {
				sv.Passphrase = ""
			}
		}
	}
	if incoming.Variables != nil {
		secretSet := incoming.SecretVarKeySet()
		for _, k := range orig.SecretVarKeys {
			secretSet[k] = true
		}
		for k, v := range incoming.Variables {
			if v == SecretMask && secretSet[k] {
				if origVal, ok := orig.Variables[k]; ok {
					incoming.Variables[k] = origVal
				} else {
					incoming.Variables[k] = ""
				}
			}
		}
	}
	return incoming
}

// LoadRawEnvConfig 从磁盘读取并校验环境配置（合并 secrets.json，不展开 ${ENV} 占位符，用于 Web 编辑与展示）
func LoadRawEnvConfig(filePath string) (*EnvConfig, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件 %q 失败: %w", filePath, err)
	}
	var cfg EnvConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件 %q 失败: %w", filePath, err)
	}

	secretsPath := SecretsPathForEnvFile(filePath)
	sec, secErr := LoadSecretsFile(secretsPath)
	if secErr != nil {
		return nil, secErr
	}

	needsMigration := false
	for i := range cfg.Servers {
		sv := &cfg.Servers[i]
		if sv.Password != "" || sv.Passphrase != "" {
			needsMigration = true
		}
		if sSec, ok := sec.Servers[sv.ID]; ok {
			if sSec.Password != "" {
				sv.Password = sSec.Password
			}
			if sSec.Passphrase != "" {
				sv.Passphrase = sSec.Passphrase
			}
		}
	}
	if len(cfg.SecretVarKeys) > 0 {
		if cfg.Variables == nil {
			cfg.Variables = map[string]string{}
		}
		for _, k := range cfg.SecretVarKeys {
			if cfg.Variables[k] != "" {
				needsMigration = true
			}
			if v, ok := sec.Variables[k]; ok && v != "" {
				cfg.Variables[k] = v
			}
		}
	}

	if err := ValidateAndNormalize(&cfg); err != nil {
		return nil, fmt.Errorf("配置校验失败: %w", err)
	}
	if needsMigration {
		// 静默将旧版主配置中的明文凭据迁移至独立的 secrets.json（迁移失败不阻断读取）
		_ = saveEnvConfigInternal(filePath, &cfg, false)
	}
	return &cfg, nil
}

// LoadEnvConfig 从磁盘读取环境配置，校验并展开凭据环境变量
func LoadEnvConfig(filePath string) (*EnvConfig, error) {
	cfg, err := LoadRawEnvConfig(filePath)
	if err != nil {
		return nil, err
	}
	return ExpandEnvVariables(cfg), nil
}

// writeJSONAtomic 以不转义 HTML 的缩进 JSON 格式通过临时文件原子写入目标路径
func writeJSONAtomic(filePath, tmpPattern string, v any) error {
	return writeJSONAtomicWithPerm(filePath, tmpPattern, v, 0644)
}

func writeJSONAtomicWithPerm(filePath, tmpPattern string, v any, perm os.FileMode) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(buf.Bytes()); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入临时配置文件失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("关闭临时配置文件失败: %w", err)
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("原子替换配置文件失败: %w", err)
	}
	return nil
}

// SaveEnvConfig 校验并通过临时文件原子写入磁盘（敏感凭据自动隔离至 <env>.secrets.json，主配置可安全入 Git）
func SaveEnvConfig(filePath string, cfg *EnvConfig) error {
	return saveEnvConfigInternal(filePath, cfg, true)
}

func saveEnvConfigInternal(filePath string, cfg *EnvConfig, touchUpdatedAt bool) error {
	if err := ValidateAndNormalize(cfg); err != nil {
		return err
	}
	if touchUpdatedAt {
		cfg.Meta.UpdatedAt = time.Now().UnixMilli()
	}

	publicCfg := cloneEnvConfig(cfg)
	sec := &EnvSecrets{
		Version:   1,
		Servers:   make(map[string]ServerSecret),
		Variables: make(map[string]string),
	}
	for i := range publicCfg.Servers {
		sv := &publicCfg.Servers[i]
		if sv.Password != "" || sv.Passphrase != "" {
			sec.Servers[sv.ID] = ServerSecret{
				Password:   sv.Password,
				Passphrase: sv.Passphrase,
			}
			sv.Password = ""
			sv.Passphrase = ""
		}
	}
	for _, k := range publicCfg.SecretVarKeys {
		if v, ok := publicCfg.Variables[k]; ok {
			if v != "" {
				sec.Variables[k] = v
			}
			publicCfg.Variables[k] = ""
		}
	}

	secretsPath := SecretsPathForEnvFile(filePath)
	_, existingSecErr := os.Stat(secretsPath)
	if sec.HasAnySecret() || existingSecErr == nil {
		if err := SaveSecretsAtomic(secretsPath, sec); err != nil {
			return err
		}
	}
	if err := writeJSONAtomic(filePath, ".env-*.tmp", publicCfg); err != nil {
		return err
	}
	EnsureWorkspacesGitignore(filepath.Dir(filePath))
	return nil
}
