package deployer

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"

	"golang.org/x/crypto/ssh"
)

// 服务运行态常量
const (
	ServiceStateRunning   = "running"
	ServiceStateUnhealthy = "unhealthy"
	ServiceStateStopped   = "stopped"
	ServiceStateUnknown   = "unknown"
)

// ServiceStatusResult 单个任务×服务器节点的实时运行态结果
type ServiceStatusResult struct {
	TaskID     string `json:"taskId"`
	TaskName   string `json:"taskName"`
	ServerID   string `json:"serverId"`
	ServerName string `json:"serverName"`
	ServerHost string `json:"serverHost"`
	State      string `json:"state"` // running | unhealthy | stopped | unknown
	Source     string `json:"source,omitempty"`
	Detail     string `json:"detail,omitempty"`
	LatencyMs  int64  `json:"latencyMs"`
	CheckedAt  int64  `json:"checkedAt"`
}

// ServiceActionResult 服务启停/重启执行结果
type ServiceActionResult struct {
	TaskID     string `json:"taskId"`
	ServerID   string `json:"serverId"`
	Action     string `json:"action"` // start | stop | restart
	OK         bool   `json:"ok"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// DiskUsageItem 主机磁盘挂载点使用率
type DiskUsageItem struct {
	Mount      string `json:"mount"`
	Total      string `json:"total"`
	Used       string `json:"used"`
	Avail      string `json:"avail"`
	UsePercent int    `json:"usePercent"`
}

// ListeningPortItem 主机监听端口条目
type ListeningPortItem struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    string `json:"port"`
	Process string `json:"process,omitempty"`
}

// HostPulseResult 主机资源与端口巡检快照
type HostPulseResult struct {
	ServerID       string              `json:"serverId"`
	ServerName     string              `json:"serverName"`
	ServerHost     string              `json:"serverHost"`
	OK             bool                `json:"ok"`
	Error          string              `json:"error,omitempty"`
	LatencyMs      int64               `json:"latencyMs"`
	OS             string              `json:"os,omitempty"`
	Uptime         string              `json:"uptime,omitempty"`
	LoadAvg        string              `json:"loadAvg,omitempty"`
	CPUCores       int                 `json:"cpuCores,omitempty"`
	MemTotalMB     int64               `json:"memTotalMB,omitempty"`
	MemUsedMB      int64               `json:"memUsedMB,omitempty"`
	MemPercent     int                 `json:"memPercent,omitempty"`
	Disks          []DiskUsageItem     `json:"disks,omitempty"`
	ListeningPorts []ListeningPortItem `json:"listeningPorts,omitempty"`
	CheckedAt      int64               `json:"checkedAt"`
}

// DetectLocalGitMeta 静默采集本地工作目录的 Git 分支与提交哈希（非 Git 仓库或失败时返回 nil）
func DetectLocalGitMeta(workDir string) *GitMetadata {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		configureLocalCmd(cmd)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}

	commit, err := runGit("rev-parse", "HEAD")
	if err != nil || commit == "" {
		return nil
	}
	branch, _ := runGit("rev-parse", "--abbrev-ref", "HEAD")
	statusOut, _ := runGit("status", "--porcelain")
	shortCommit := commit
	if len(shortCommit) > 8 {
		shortCommit = shortCommit[:8]
	}
	return &GitMetadata{
		Branch:      branch,
		Commit:      commit,
		ShortCommit: shortCommit,
		Dirty:       statusOut != "",
	}
}

// BuildLogStreamCommand 构造安全转义的远端实时日志流命令（使用 exec 直接替换子 Shell，防止断开残留僵尸进程）
func BuildLogStreamCommand(src config.LogSourceConfig) (string, error) {
	target := strings.TrimSpace(src.Target)
	if target == "" {
		return "", fmt.Errorf("日志源目标不能为空")
	}
	lines := src.Lines
	if lines <= 0 {
		lines = 200
	}
	if lines > 2000 {
		lines = 2000
	}
	mode := strings.ToLower(strings.TrimSpace(src.Mode))
	if mode == "" {
		mode = config.LogModeFile
	}
	quoted := shellSingleQuote(target)
	switch mode {
	case config.LogModeFile:
		return fmt.Sprintf("exec tail -n %d -F %s", lines, quoted), nil
	case config.LogModeSystemd:
		return fmt.Sprintf("exec journalctl -u %s -n %d -f --no-pager", quoted, lines), nil
	case config.LogModeDocker:
		return fmt.Sprintf("exec docker logs --tail %d -f %s", lines, quoted), nil
	default:
		return "", fmt.Errorf("不支持的日志采集模式 %q（可选: file | systemd | docker）", src.Mode)
	}
}

// StreamRemoteLogs 基于 SSHPool 实时流式读取远端服务日志，ctx 取消时立即发送信号并关闭会话（零僵尸进程）
func StreamRemoteLogs(ctx context.Context, pool *SSHPool, server config.ServerConfig, src config.LogSourceConfig, redactor *config.SecretRedactor, onLine func(string)) error {
	cmdStr, err := BuildLogStreamCommand(src)
	if err != nil {
		return err
	}
	log := logger.NewServiceLogger("OPS-LOG@"+server.Name, 0)
	pc, err := pool.Acquire(ctx, server, log)
	if err != nil {
		return err
	}
	defer pc.Release()

	session, err := pc.Client.client.NewSession()
	if err != nil {
		pc.Invalidate()
		return fmt.Errorf("创建日志流 SSH 会话失败: %w", err)
	}
	defer session.Close()

	stdout, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return err
	}

	stopWatch := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGTERM)
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
	})
	defer stopWatch()

	if err := session.Start(cmdStr); err != nil {
		return fmt.Errorf("启动远端日志流失败: %w", err)
	}

	emit := func(line string) {
		if redactor != nil {
			line = redactor.Redact(line)
		}
		if onLine != nil {
			onLine(line)
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		streamOutputFn(stdout, emit)
	}()
	go func() {
		defer wg.Done()
		streamOutputFn(stderr, emit)
	}()

	waitErr := session.Wait()
	wg.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if waitErr != nil && waitErr != io.EOF {
		return waitErr
	}
	return nil
}

// CheckServiceStatus 检测单个任务在指定服务器上的实时运行态（优先 Ops.StatusCommand，否则自动推导复用 health_check）
func CheckServiceStatus(ctx context.Context, pool *SSHPool, server config.ServerConfig, task config.TaskConfig, envID, envName, envLevel string, envVars map[string]string) ServiceStatusResult {
	start := time.Now()
	res := ServiceStatusResult{
		TaskID:     task.ID,
		TaskName:   task.Name,
		ServerID:   server.ID,
		ServerName: server.Name,
		ServerHost: server.Host,
		State:      ServiceStateUnknown,
		CheckedAt:  time.Now().UnixMilli(),
	}

	vars := config.BuildStepVars(envID, envName, envLevel, envVars, task, &server, "ops")
	log := logger.NewServiceLogger("OPS-STATUS@"+server.Name, 0)

	// 1. 优先使用任务显式配置的状态检测命令
	if task.Ops != nil && strings.TrimSpace(task.Ops.StatusCommand) != "" {
		res.Source = "status_cmd"
		pc, err := pool.Acquire(ctx, server, log)
		if err != nil {
			res.State = ServiceStateUnhealthy
			res.Detail = "SSH 连接失败: " + err.Error()
			res.LatencyMs = time.Since(start).Milliseconds()
			return res
		}
		defer pc.Release()

		cmd := config.RenderTemplate(task.Ops.StatusCommand, vars)
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, runErr := pc.Client.ExecuteRemoteCapture(cmdCtx, cmd)
		res.LatencyMs = time.Since(start).Milliseconds()
		out = strings.TrimSpace(out)
		if runes := []rune(out); len(runes) > 240 {
			out = string(runes[:240]) + "..."
		}
		if runErr == nil {
			res.State = ServiceStateRunning
			if out != "" {
				res.Detail = out
			} else {
				res.Detail = "状态检测命令返回正常 (exit 0)"
			}
		} else {
			res.State = ServiceStateStopped
			if out != "" {
				res.Detail = out
			} else {
				res.Detail = runErr.Error()
			}
		}
		return res
	}

	// 2. 自动推导：复用任务中已启用的 health_check 步骤
	var hcStep *config.StepConfig
	for i := range task.Steps {
		st := &task.Steps[i]
		if st.IsEnabled() && st.Type == config.StepHealthCheck {
			cp := RenderStepWithVars(*st, vars, "", "")
			hcStep = &cp
			break
		}
	}
	if hcStep == nil {
		res.State = ServiceStateUnknown
		res.Detail = "未配置状态命令或健康检查步骤"
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	res.Source = "health_check"
	pc, err := pool.Acquire(ctx, server, log)
	if err != nil {
		res.State = ServiceStateUnhealthy
		res.Detail = "SSH 连接失败: " + err.Error()
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	defer pc.Release()

	hcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	hcStep.TimeoutSec = 8
	hcStep.IntervalSec = 2
	if err := RunHealthCheck(hcCtx, pc.Client, server, *hcStep, nil); err != nil {
		res.State = ServiceStateUnhealthy
		res.Detail = err.Error()
	} else {
		res.State = ServiceStateRunning
		if hcStep.CheckMode == "http" {
			res.Detail = "HTTP 探活正常: " + hcStep.CheckURL
		} else {
			res.Detail = fmt.Sprintf("TCP 端口 %d 探活正常", hcStep.CheckPort)
		}
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	return res
}

// RunServiceAction 在目标机执行服务的 start / stop / restart 命令
func RunServiceAction(ctx context.Context, pool *SSHPool, server config.ServerConfig, task config.TaskConfig, action, envID, envName, envLevel string, envVars map[string]string, redactor *config.SecretRedactor) ServiceActionResult {
	start := time.Now()
	act := strings.ToLower(strings.TrimSpace(action))
	res := ServiceActionResult{
		TaskID:   task.ID,
		ServerID: server.ID,
		Action:   act,
	}
	var rawCmd string
	if task.Ops != nil {
		switch act {
		case "start":
			rawCmd = task.Ops.StartCommand
		case "stop":
			rawCmd = task.Ops.StopCommand
		case "restart":
			rawCmd = task.Ops.RestartCommand
		}
	}
	if strings.TrimSpace(rawCmd) == "" {
		res.Error = fmt.Sprintf("任务 %q 未配置 %s 命令", task.Name, act)
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	vars := config.BuildStepVars(envID, envName, envLevel, envVars, task, &server, "ops")
	cmd := config.RenderTemplate(rawCmd, vars)
	log := logger.NewServiceLogger("OPS-ACT@"+server.Name, 0)
	pc, err := pool.Acquire(ctx, server, log)
	if err != nil {
		res.Error = "SSH 连接失败: " + err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}
	defer pc.Release()

	actCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var lines []string
	runErr := pc.Client.ExecuteRemoteCommandWithOptions(actCtx, cmd, true, func(line string) {
		if redactor != nil {
			line = redactor.Redact(line)
		}
		lines = append(lines, line)
	})
	res.DurationMs = time.Since(start).Milliseconds()
	res.Output = strings.Join(lines, "\n")
	if runErr != nil {
		res.OK = false
		res.Error = runErr.Error()
		return res
	}
	res.OK = true
	return res
}

const hostPulseScript = `
echo "===OS==="
(grep -m1 '^PRETTY_NAME=' /etc/os-release 2>/dev/null | cut -d= -f2- | tr -d '"' || uname -sr)
echo "===UPTIME==="
(uptime -p 2>/dev/null || uptime | sed 's/.*up //;s/, *[0-9]* user.*//')
echo "===LOAD==="
(cat /proc/loadavg 2>/dev/null | awk '{print $1" "$2" "$3}' || uptime | awk -F'load average:' '{print $2}')
echo "===CPU==="
(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1)
echo "===MEM==="
(free -m 2>/dev/null | awk '/^Mem:/ {print $2" "$3}')
echo "===DISK==="
(df -P -h 2>/dev/null | awk 'NR>1 && $1 !~ /^(tmpfs|devtmpfs|overlay|shm)/ {print $6"\t"$2"\t"$3"\t"$4"\t"$5}' | head -n 12)
echo "===PORTS==="
(ss -tlnp 2>/dev/null | awk 'NR>1 {print $1"\t"$4"\t"$6}' | head -n 40 || netstat -tlnp 2>/dev/null | awk 'NR>2 {print $1"\t"$4"\t"$7}' | head -n 40)
`

// InspectHostPulse 单次 SSH 复合探测采集主机 OS/Uptime/Load/CPU/内存/磁盘与监听端口
func InspectHostPulse(ctx context.Context, pool *SSHPool, server config.ServerConfig) HostPulseResult {
	start := time.Now()
	res := HostPulseResult{
		ServerID:   server.ID,
		ServerName: server.Name,
		ServerHost: server.Host,
		CheckedAt:  time.Now().UnixMilli(),
	}
	log := logger.NewServiceLogger("OPS-PULSE@"+server.Name, 0)
	pc, err := pool.Acquire(ctx, server, log)
	if err != nil {
		res.Error = err.Error()
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	defer pc.Release()

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := pc.Client.ExecuteRemoteCapture(probeCtx, hostPulseScript)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil && strings.TrimSpace(out) == "" {
		res.Error = err.Error()
		return res
	}
	ParseHostPulseOutput(out, &res)
	res.OK = true
	return res
}

// ParseHostPulseOutput 解析复合巡检脚本标准输出（纯函数，便于单测）
func ParseHostPulseOutput(raw string, res *HostPulseResult) {
	if res == nil {
		return
	}
	section := ""
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "===") && strings.HasSuffix(trim, "===") {
			section = strings.Trim(trim, "=")
			continue
		}
		if trim == "" {
			continue
		}
		switch section {
		case "OS":
			if res.OS == "" {
				res.OS = trim
			}
		case "UPTIME":
			if res.Uptime == "" {
				res.Uptime = trim
			}
		case "LOAD":
			if res.LoadAvg == "" {
				res.LoadAvg = trim
			}
		case "CPU":
			if n, err := strconv.Atoi(trim); err == nil && n > 0 {
				res.CPUCores = n
			}
		case "MEM":
			fields := strings.Fields(trim)
			if len(fields) >= 2 {
				total, _ := strconv.ParseInt(fields[0], 10, 64)
				used, _ := strconv.ParseInt(fields[1], 10, 64)
				res.MemTotalMB = total
				res.MemUsedMB = used
				if total > 0 {
					res.MemPercent = int((used * 100) / total)
				}
			}
		case "DISK":
			parts := strings.Split(line, "\t")
			if len(parts) < 5 {
				parts = strings.Fields(trim)
			}
			if len(parts) >= 5 {
				pctStr := strings.TrimSuffix(strings.TrimSpace(parts[4]), "%")
				pct, _ := strconv.Atoi(pctStr)
				res.Disks = append(res.Disks, DiskUsageItem{
					Mount:      strings.TrimSpace(parts[0]),
					Total:      strings.TrimSpace(parts[1]),
					Used:       strings.TrimSpace(parts[2]),
					Avail:      strings.TrimSpace(parts[3]),
					UsePercent: pct,
				})
			}
		case "PORTS":
			parts := strings.Split(line, "\t")
			if len(parts) < 2 {
				parts = strings.Fields(trim)
			}
			if len(parts) >= 2 {
				addr := strings.TrimSpace(parts[1])
				port := ""
				if idx := strings.LastIndex(addr, ":"); idx >= 0 && idx+1 < len(addr) {
					port = addr[idx+1:]
				}
				proc := ""
				if len(parts) >= 3 {
					proc = strings.TrimSpace(parts[2])
				}
				res.ListeningPorts = append(res.ListeningPorts, ListeningPortItem{
					Proto:   strings.TrimSpace(parts[0]),
					Address: addr,
					Port:    port,
					Process: proc,
				})
			}
		}
	}
}
