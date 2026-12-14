package deployer

import (
	"context"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

// ServerInspectResult 单台服务器连通与基础状态探测结果
type ServerInspectResult struct {
	ServerID    string `json:"serverId"`
	ServerName  string `json:"serverName"`
	Host        string `json:"host"`
	OK          bool   `json:"ok"`
	LatencyMs   int64  `json:"latencyMs,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	OSInfo      string `json:"osInfo,omitempty"`
	DiskUsage   string `json:"diskUsage,omitempty"`
	DiskAvail   string `json:"diskAvail,omitempty"`
	Error       string `json:"error,omitempty"`
}

// PreflightItem 发布前预检项结果
type PreflightItem struct {
	Scope   string `json:"scope"` // local | server | remote_path
	Target  string `json:"target"`
	Status  string `json:"status"` // ok | warn | error
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

// StepPreview 变量展开后的单步真实指令/路径预览
type StepPreview struct {
	TaskName   string `json:"taskName"`
	ServerName string `json:"serverName"`
	StepName   string `json:"stepName"`
	StepType   string `json:"stepType"`
	Summary    string `json:"summary"`
}

// PreflightReport 发布前预检总报告
type PreflightReport struct {
	OK         bool            `json:"ok"`
	ErrorCount int             `json:"errorCount"`
	WarnCount  int             `json:"warnCount"`
	Items      []PreflightItem `json:"items"`
	Previews   []StepPreview   `json:"previews,omitempty"`
}

// InspectServer 对单台服务器执行 SSH 测通并采集 OS 与根分区磁盘状态
func InspectServer(ctx context.Context, server config.ServerConfig) ServerInspectResult {
	res := ServerInspectResult{
		ServerID:   server.ID,
		ServerName: server.Name,
		Host:       server.Host,
	}
	start := time.Now()
	client, err := NewSSHClientContext(ctx, server, logger.NewServiceLogger("Inspect", 0))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer client.Close()

	res.OK = true
	res.LatencyMs = time.Since(start).Milliseconds()
	res.Fingerprint = client.Fingerprint()

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, capErr := client.ExecuteRemoteCapture(probeCtx, "uname -sr 2>/dev/null; df -hP / 2>/dev/null | tail -n 1")
	if capErr == nil {
		lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
		var nonEmpty []string
		for _, l := range lines {
			if t := strings.TrimSpace(l); t != "" {
				nonEmpty = append(nonEmpty, t)
			}
		}
		if len(nonEmpty) >= 1 && !strings.HasPrefix(nonEmpty[0], "/") {
			res.OSInfo = nonEmpty[0]
		}
		if len(nonEmpty) >= 1 {
			dfLine := nonEmpty[len(nonEmpty)-1]
			fields := strings.Fields(dfLine)
			if len(fields) >= 5 && strings.HasSuffix(fields[4], "%") {
				res.DiskAvail = fields[3]
				res.DiskUsage = fields[4]
			}
		}
	}
	return res
}

// PreflightCheck 执行发布前快速预检（本地目录/产物、并发 SSH 连通与磁盘/远端目录权限，以及变量渲染预览）
func PreflightCheck(ctx context.Context, cfg *config.EnvConfig, plan *RunPlan) *PreflightReport {
	report := &PreflightReport{
		OK:    true,
		Items: make([]PreflightItem, 0),
	}
	if plan == nil {
		report.OK = false
		report.ErrorCount = 1
		report.Items = append(report.Items, PreflightItem{
			Scope:   "local",
			Target:  "发布计划",
			Status:  "error",
			Message: "发布计划为空",
		})
		return report
	}

	type serverTargets struct {
		server      config.ServerConfig
		remotePaths []string
		seenPaths   map[string]bool
	}
	srvMap := make(map[string]*serverTargets)
	var srvOrder []string

	for _, stage := range plan.Stages {
		for _, pt := range stage {
			t := pt.Task
			baseVars := config.BuildStepVars(plan.EnvID, plan.EnvName, plan.EnvLevel, plan.EnvVars, t, nil, plan.RunID)
			taskWorkDir := config.RenderTemplate(t.WorkDir, baseVars)
			resolvedTaskDir := config.ResolveWorkDir(plan.WorkspaceRoot, taskWorkDir, "")
			if resolvedTaskDir != "" {
				if fi, err := os.Stat(resolvedTaskDir); err != nil || !fi.IsDir() {
					report.Items = append(report.Items, PreflightItem{
						Scope:   "local",
						Target:  t.Name + " 工作目录",
						Status:  "error",
						Message: fmt.Sprintf("本地目录 %q 不存在或不可访问", resolvedTaskDir),
					})
				} else {
					report.Items = append(report.Items, PreflightItem{
						Scope:   "local",
						Target:  t.Name + " 工作目录",
						Status:  "ok",
						Message: "工作目录可访问: " + resolvedTaskDir,
					})
				}
			}

			hasPriorBuild := false
			for _, rawSt := range t.Steps {
				if !rawSt.IsEnabled() || (pt.SkipStepIDs != nil && pt.SkipStepIDs[rawSt.ID]) {
					continue
				}
				if rawSt.Type == config.StepLocalCmd {
					if !(pt.SkipLocalOnce && rawSt.IsRunOnce()) {
						hasPriorBuild = true
					}
					st := RenderStepWithVars(rawSt, baseVars, plan.WorkspaceRoot, taskWorkDir)
					report.Previews = append(report.Previews, StepPreview{
						TaskName:   t.Name,
						ServerName: "本机控制端",
						StepName:   st.Name,
						StepType:   st.Type,
						Summary:    summarizeStepPreview(st),
					})
					continue
				}

				if rawSt.Type == config.StepUpload {
					stLocal := RenderStepWithVars(rawSt, baseVars, plan.WorkspaceRoot, taskWorkDir)
					if sources, err := resolveLocalSources(stLocal.LocalPath, resolvedTaskDir); err != nil {
						if hasPriorBuild {
							report.Items = append(report.Items, PreflightItem{
								Scope:   "local",
								Target:  t.Name + " / " + stLocal.Name,
								Status:  "warn",
								Message: "本地产物暂不存在（将由前置本地命令构建生成）",
								Detail:  stLocal.LocalPath,
							})
						} else {
							report.Items = append(report.Items, PreflightItem{
								Scope:   "local",
								Target:  t.Name + " / " + stLocal.Name,
								Status:  "error",
								Message: err.Error(),
							})
						}
					} else {
						report.Items = append(report.Items, PreflightItem{
							Scope:   "local",
							Target:  t.Name + " / " + stLocal.Name,
							Status:  "ok",
							Message: fmt.Sprintf("已匹配 %d 个本地待传路径", len(sources)),
							Detail:  stLocal.LocalPath,
						})
					}
				}

				redactor := config.NewSecretRedactor(plan.SecretValues)
				for _, srv := range pt.Servers {
					srvVars := config.BuildStepVars(plan.EnvID, plan.EnvName, plan.EnvLevel, plan.EnvVars, t, &srv, plan.RunID)
					srvTaskDir := config.RenderTemplate(t.WorkDir, srvVars)
					st := RenderStepWithVars(rawSt, srvVars, plan.WorkspaceRoot, srvTaskDir)
					report.Previews = append(report.Previews, StepPreview{
						TaskName:   t.Name,
						ServerName: srv.Name,
						StepName:   st.Name,
						StepType:   st.Type,
						Summary:    redactor.Redact(summarizeStepPreview(st)),
					})

					if st.Type == config.StepUpload && strings.TrimSpace(st.RemotePath) != "" {
						stKey := srv.ID
						entry, ok := srvMap[stKey]
						if !ok {
							entry = &serverTargets{server: srv, seenPaths: make(map[string]bool)}
							srvMap[stKey] = entry
							srvOrder = append(srvOrder, stKey)
						}
						rp := strings.ReplaceAll(strings.TrimSpace(st.RemotePath), "\\", "/")
						if !entry.seenPaths[rp] {
							entry.seenPaths[rp] = true
							entry.remotePaths = append(entry.remotePaths, rp)
						}
					}
				}
			}

			for _, srv := range pt.Servers {
				if _, ok := srvMap[srv.ID]; !ok {
					srvMap[srv.ID] = &serverTargets{server: srv, seenPaths: make(map[string]bool)}
					srvOrder = append(srvOrder, srv.ID)
				}
			}
		}
	}

	maxWorkers := plan.MaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = config.DefaultMaxWorkers
	}
	sem := make(chan struct{}, maxWorkers)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, sid := range srvOrder {
		target := srvMap[sid]
		wg.Add(1)
		go func(tg *serverTargets) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			items := inspectServerForPreflight(ctx, tg.server, tg.remotePaths)
			mu.Lock()
			report.Items = append(report.Items, items...)
			mu.Unlock()
		}(target)
	}
	wg.Wait()

	for _, it := range report.Items {
		switch it.Status {
		case "error":
			report.ErrorCount++
		case "warn":
			report.WarnCount++
		}
	}
	report.OK = report.ErrorCount == 0
	return report
}

func inspectServerForPreflight(ctx context.Context, srv config.ServerConfig, remotePaths []string) []PreflightItem {
	var items []PreflightItem
	start := time.Now()
	client, err := NewSSHClientContext(ctx, srv, logger.NewServiceLogger("Preflight", 0))
	if err != nil {
		items = append(items, PreflightItem{
			Scope:   "server",
			Target:  fmt.Sprintf("%s (%s)", srv.Name, srv.Host),
			Status:  "error",
			Message: "SSH 连通失败: " + err.Error(),
		})
		return items
	}
	defer client.Close()

	latencyMs := time.Since(start).Milliseconds()
	var osInfo, diskUsage, diskAvail string
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	out, capErr := client.ExecuteRemoteCapture(probeCtx, "uname -sr 2>/dev/null; df -hP / 2>/dev/null | tail -n 1")
	cancel()
	if capErr == nil {
		lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
		var nonEmpty []string
		for _, l := range lines {
			if t := strings.TrimSpace(l); t != "" {
				nonEmpty = append(nonEmpty, t)
			}
		}
		if len(nonEmpty) >= 1 && !strings.HasPrefix(nonEmpty[0], "/") {
			osInfo = nonEmpty[0]
		}
		if len(nonEmpty) >= 1 {
			fields := strings.Fields(nonEmpty[len(nonEmpty)-1])
			if len(fields) >= 5 && strings.HasSuffix(fields[4], "%") {
				diskAvail = fields[3]
				diskUsage = fields[4]
			}
		}
	}

	status := "ok"
	msg := fmt.Sprintf("SSH 连通正常 (%dms)", latencyMs)
	if diskUsage != "" {
		msg += fmt.Sprintf(" · 根分区已用 %s (可用 %s)", diskUsage, diskAvail)
		pctStr := strings.TrimSuffix(diskUsage, "%")
		if pct, pErr := strconv.Atoi(pctStr); pErr == nil && pct >= 90 {
			status = "warn"
			msg += " · 磁盘空间紧张"
		}
	}
	items = append(items, PreflightItem{
		Scope:   "server",
		Target:  fmt.Sprintf("%s (%s)", srv.Name, srv.Host),
		Status:  status,
		Message: msg,
		Detail:  osInfo,
	})

	for _, rp := range remotePaths {
		if config.IsDangerousRemotePath(rp) {
			items = append(items, PreflightItem{
				Scope:   "remote_path",
				Target:  fmt.Sprintf("%s -> %s", srv.Name, rp),
				Status:  "error",
				Message: "远端路径命中高危系统目录保护",
			})
			continue
		}
		checkDir := strings.TrimRight(rp, "/")
		if !strings.HasSuffix(rp, "/") && path.Ext(checkDir) != "" {
			checkDir = path.Dir(checkDir)
		}
		if checkDir == "" || checkDir == "." {
			checkDir = "."
		}
		cmd := fmt.Sprintf(
			`d=%s; while [ ! -e "$d" ] && [ "$d" != "/" ] && [ "$d" != "." ]; do d=$(dirname "$d"); done; [ -w "$d" ]`,
			shellSingleQuote(checkDir),
		)
		pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
		pErr := client.executeRemoteProbeQuiet(pCtx, cmd)
		pCancel()
		if pErr != nil {
			items = append(items, PreflightItem{
				Scope:   "remote_path",
				Target:  fmt.Sprintf("%s -> %s", srv.Name, rp),
				Status:  "warn",
				Message: "远端目标目录或父目录当前不可写（若依赖前置命令提权可忽略）",
			})
		} else {
			items = append(items, PreflightItem{
				Scope:   "remote_path",
				Target:  fmt.Sprintf("%s -> %s", srv.Name, rp),
				Status:  "ok",
				Message: "远端目标目录可写",
			})
		}
	}
	return items
}

func summarizeStepPreview(st config.StepConfig) string {
	switch st.Type {
	case config.StepLocalCmd:
		dirPrefix := ""
		if st.WorkDir != "" {
			dirPrefix = "[" + st.WorkDir + "] "
		}
		return dirPrefix + strings.ReplaceAll(strings.TrimSpace(st.Command), "\n", " ; ")
	case config.StepUpload:
		mode := st.TransferMode
		if mode == "" {
			mode = "sftp"
		}
		return fmt.Sprintf("%s -> %s (模式: %s)", st.LocalPath, st.RemotePath, mode)
	case config.StepRemoteCmd:
		return strings.ReplaceAll(strings.TrimSpace(st.Command), "\n", " ; ")
	case config.StepHealthCheck:
		if st.CheckMode == "http" {
			return "HTTP GET " + st.CheckURL
		}
		return fmt.Sprintf("TCP 127.0.0.1:%d", st.CheckPort)
	default:
		return st.RemotePath
	}
}
