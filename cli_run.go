package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
	"multi-service-deploy/web"
)

func runCLI(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var (
		envID     string
		wsDir     string
		presetID  string
		tasksCSV  string
		strategy  string
		note      string
		preflight bool
		yes       bool
	)
	fs.StringVar(&envID, "e", "", "环境标识（默认读取当前活动环境）")
	fs.StringVar(&wsDir, "d", config.DefaultWorkspaceDir, "工作空间目录")
	fs.StringVar(&presetID, "p", "", "常用组合 ID")
	fs.StringVar(&tasksCSV, "t", "", "逗号分隔的任务 ID 列表")
	fs.StringVar(&strategy, "strategy", "", "覆盖多机策略 (parallel | rolling | canary)")
	fs.StringVar(&note, "note", "", "发布备注")
	fs.BoolVar(&preflight, "preflight", false, "仅执行发布前预检，不触发真实发布")
	fs.BoolVar(&yes, "yes", false, "生产环境强制确认开关")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	wsDir = config.ResolveWorkspaceDir(wsDir)
	settings, _ := config.LoadSettings(wsDir)
	if strings.TrimSpace(envID) == "" {
		if settings != nil && config.IsValidEnvID(settings.ActiveEnv) {
			envID = settings.ActiveEnv
		} else {
			envID = config.DefaultEnvID
		}
	}

	envPath, err := config.GetEnvPath(wsDir, envID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
		return 2
	}
	cfg, err := config.LoadEnvConfig(envPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] 加载环境配置失败: %v\n", err)
		return 1
	}

	plan, err := buildCLIRunPlan(cfg, envID, presetID, tasksCSV, strategy, note, settings)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
		return 2
	}

	if preflight {
		report := deployer.PreflightCheck(ctx, cfg, plan)
		for _, it := range report.Items {
			fmt.Printf("[%s] (%s) %s: %s\n", strings.ToUpper(it.Status), it.Scope, it.Target, it.Message)
		}
		if report.OK {
			fmt.Printf("预检通过（警告 %d 项）\n", report.WarnCount)
			return 0
		}
		fmt.Fprintf(os.Stderr, "预检失败：错误 %d 项，警告 %d 项\n", report.ErrorCount, report.WarnCount)
		return 1
	}

	if cfg.Meta.Level == config.EnvLevelProd && !yes {
		fmt.Fprintf(os.Stderr, "[ERROR] 目标环境 %q 为生产环境，请追加 -yes 参数确认发布\n", cfg.Meta.Name)
		return 2
	}

	envLock, lockErr := config.AcquireEnvDeployLock(wsDir, envID)
	if lockErr != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", lockErr)
		return 1
	}
	defer envLock.Release()

	var logMu sync.Mutex
	logs := make(map[string][]deployer.StepLogPayload)
	plan.OnEvent = func(ev deployer.RunEvent) {
		switch ev.Type {
		case deployer.EventStepLog:
			if p, ok := ev.Payload.(deployer.StepLogPayload); ok {
				logMu.Lock()
				list := logs[p.NodeKey]
				if len(list) >= 2000 {
					copy(list, list[1:])
					list[len(list)-1] = p
				} else {
					list = append(list, p)
				}
				logs[p.NodeKey] = list
				logMu.Unlock()
				fmt.Printf("[%s][%s][%s] %s\n", p.Time, p.NodeKey, p.Level, p.Text)
			}
		case deployer.EventNodeFinished:
			if p, ok := ev.Payload.(deployer.NodeFinishedPayload); ok {
				logger.System("节点 [%s] 结束: status=%s (%dms)", p.NodeKey, p.Status, p.DurationMs)
			}
		}
	}

	rec, execErr := deployer.ExecutePlan(ctx, plan)
	if rec != nil {
		if archErr := web.ArchiveRunRecord(wsDir, envID, rec, logs); archErr != nil {
			fmt.Fprintf(os.Stderr, "[WARN] 归档发布历史失败: %v\n", archErr)
		}
	}
	if execErr != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", execErr)
		return 1
	}
	if rec == nil || rec.Status != deployer.StatusSuccess {
		return 1
	}
	return 0
}

func buildCLIRunPlan(cfg *config.EnvConfig, envID, presetID, tasksCSV, strategy, note string, settings *config.Settings) (*deployer.RunPlan, error) {
	strategyNorm, ok := config.NormalizeDeployStrategy(strategy)
	if !ok {
		return nil, fmt.Errorf("不支持的发布策略 %q（可选: parallel | rolling | canary）", strategy)
	}
	var rawStages [][]string
	if pid := strings.TrimSpace(presetID); pid != "" {
		preset := cfg.FindPreset(pid)
		if preset == nil {
			return nil, fmt.Errorf("组合 %q 不存在", pid)
		}
		for _, st := range preset.Stages {
			if len(st.TaskIDs) > 0 {
				rawStages = append(rawStages, st.TaskIDs)
			}
		}
	} else if csv := strings.TrimSpace(tasksCSV); csv != "" {
		var ids []string
		for _, part := range strings.Split(csv, ",") {
			if tid := strings.TrimSpace(part); tid != "" {
				ids = append(ids, tid)
			}
		}
		if len(ids) > 0 {
			rawStages = [][]string{ids}
		}
	} else {
		var all []string
		for _, t := range cfg.Tasks {
			all = append(all, t.ID)
		}
		if len(all) > 0 {
			rawStages = [][]string{all}
		}
	}

	if len(rawStages) == 0 {
		return nil, fmt.Errorf("环境 %q 中没有可执行的任务", envID)
	}

	stages := make([][]deployer.PlanTask, 0, len(rawStages))
	for _, tids := range rawStages {
		pts := make([]deployer.PlanTask, 0, len(tids))
		for _, tid := range tids {
			t := cfg.FindTask(tid)
			if t == nil {
				return nil, fmt.Errorf("任务 %q 不存在", tid)
			}
			srvs := make([]config.ServerConfig, 0, len(t.ServerIDs))
			for _, sid := range t.ServerIDs {
				srv := cfg.FindServer(sid)
				if srv == nil {
					return nil, fmt.Errorf("任务 %q 绑定的服务器 %q 不存在", t.Name, sid)
				}
				if srv.Password == "" && strings.TrimSpace(srv.PrivateKeyPath) == "" {
					return nil, fmt.Errorf("服务器 %q 尚未配置密码或私钥", srv.Name)
				}
				srvs = append(srvs, *srv)
			}
			hasLocal := false
			for _, st := range t.Steps {
				if st.IsEnabled() && st.Type == config.StepLocalCmd && st.IsRunOnce() {
					hasLocal = true
					break
				}
			}
			if len(srvs) == 0 && !hasLocal {
				return nil, fmt.Errorf("任务 %q 未绑定目标服务器", t.Name)
			}
			pts = append(pts, deployer.PlanTask{
				Task:    *t,
				Servers: srvs,
			})
		}
		if len(pts) > 0 {
			stages = append(stages, pts)
		}
	}

	maxWorkers := config.DefaultMaxWorkers
	maxPerServer := config.DefaultMaxPerServer
	wsRoot := ""
	if settings != nil {
		if settings.MaxWorkers > 0 {
			maxWorkers = settings.MaxWorkers
		}
		maxPerServer = settings.EffectiveMaxPerServer()
		wsRoot = strings.TrimSpace(settings.WorkspaceRoot)
	}

	return &deployer.RunPlan{
		RunID:         deployer.NewRunID(),
		EnvID:         envID,
		EnvName:       cfg.Meta.Name,
		EnvLevel:      cfg.Meta.Level,
		EnvVars:       cfg.Variables,
		SecretValues:  config.CollectSecretValues(cfg),
		WorkspaceRoot: wsRoot,
		Note:          strings.TrimSpace(note),
		Trigger:       "cli",
		Strategy:      strategyNorm,
		Stages:        stages,
		MaxWorkers:    maxWorkers,
		MaxPerServer:  maxPerServer,
	}, nil
}
