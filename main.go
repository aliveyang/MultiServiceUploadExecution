package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
	"multi-service-deploy/tray"
	"multi-service-deploy/web"
)

// Version 当前版本
var Version = "2.0.0"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	args := os.Args[1:]
	if len(args) > 0 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "version", "-v", "--version":
			tray.AttachParentConsoleForCLI()
			fmt.Printf("EasyDeploy 内网多服务发布台 v%s (CGO_ENABLED=0)\n", strings.TrimPrefix(Version, "v"))
			return
		case "help", "-h", "--help":
			tray.AttachParentConsoleForCLI()
			printUsage()
			return
		case "run":
			tray.AttachParentConsoleForCLI()
			os.Exit(runCLI(ctx, args[1:]))
		case "list":
			tray.AttachParentConsoleForCLI()
			os.Exit(listCLI(args[1:]))
		case "web":
			os.Exit(startWeb(ctx, args[1:]))
		}
	}

	// 默认行为（无参数双击或带 -web/-addr 等参数）：直接启动可视发布控制台
	os.Exit(startWeb(ctx, args))
}

func printUsage() {
	fmt.Printf("EasyDeploy 内网多服务发布台 v%s\n\n", strings.TrimPrefix(Version, "v"))
	fmt.Println("用法:")
	fmt.Println("  deploy                       双击或直接运行：在系统托盘后台启动并打开控制台 (默认 127.0.0.1:8080)")
	fmt.Println("  deploy web [options]         启动 Web 发布控制台")
	fmt.Println("  deploy run [options] [tasks] 命令行无头发布（适合脚本与 CI）")
	fmt.Println("  deploy list [-e env]         查看当前环境、服务器与任务清单")
	fmt.Println("  deploy version               查看版本信息")
	fmt.Println("\n常用参数:")
	fmt.Println("  -e <env>     指定环境标识（默认使用当前活动环境或 default）")
	fmt.Println("  -p <preset>  指定常用组合 ID（用于 deploy run）")
	fmt.Println("  -j <n>       最大并发数（默认 10，0 表示默认 10）")
	fmt.Println("  -addr <addr> Web 监听地址（默认 127.0.0.1:8080）")
	fmt.Println("  -d <dir>     工作空间目录（默认 workspaces）")
	fmt.Println("  -no-tray     禁用系统托盘模式，仅在前台控制台运行")
}

func startWeb(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	var (
		webAddr string
		envID   string
		wsDir   string
		webFlag bool
		noTray  bool
	)
	fs.StringVar(&webAddr, "addr", config.DefaultListenAddr, "Web 控制台监听地址")
	fs.StringVar(&envID, "e", "", "初始选中的环境 ID")
	fs.StringVar(&envID, "w", "", "初始选中的环境 ID（兼容别名）")
	fs.StringVar(&wsDir, "d", config.DefaultWorkspaceDir, "环境数据目录")
	fs.BoolVar(&webFlag, "web", false, "启动 Web 控制台（默认即开启）")
	fs.BoolVar(&noTray, "no-tray", false, "禁用系统托盘模式（仅前台运行）")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	wsDir = config.ResolveWorkspaceDir(wsDir)
	_ = config.EnsureWorkspaceDir(wsDir)

	autoOpen := os.Getenv("DEPLOY_NO_OPEN") != "1"
	if st, err := config.LoadSettings(wsDir); err == nil && st != nil {
		if strings.TrimSpace(st.ListenAddr) != "" && webAddr == config.DefaultListenAddr {
			webAddr = strings.TrimSpace(st.ListenAddr)
		}
		if st.AutoOpenBrowser != nil {
			autoOpen = autoOpen && *st.AutoOpenBrowser
		}
	}

	srv := web.NewServer(webAddr, wsDir)
	if envID != "" && config.IsValidEnvID(envID) {
		srv.SetCurrentEnv(envID)
	}

	useTray := tray.Available() && !noTray && os.Getenv("DEPLOY_NO_TRAY") != "1"
	if !useTray {
		tray.AttachParentConsoleForCLI()
		if err := srv.StartContext(ctx, autoOpen); err != nil {
			logger.Error("启动 Web 控制台失败: %v", err)
			return 1
		}
		return 0
	}

	tray.HideStandaloneConsole()

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	readyCh := make(chan string, 1)
	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- srv.StartContextWithReady(runCtx, autoOpen, func(accessURL string) {
			readyCh <- accessURL
		})
	}()

	var accessURL string
	select {
	case accessURL = <-readyCh:
	case err := <-srvErrCh:
		if existingURL, ok := web.ProbeExistingInstance(webAddr); ok {
			web.OpenBrowser(existingURL)
			return 0
		}
		if err != nil {
			logger.Error("启动 Web 控制台失败: %v", err)
			tray.ShowError("EasyDeploy 启动失败", err.Error())
			return 1
		}
		return 0
	}

	trayErr := tray.Run(runCtx, tray.Options{
		Tooltip: fmt.Sprintf("EasyDeploy 发布台 (%s)", accessURL),
		URL:     accessURL,
		IconICO: web.FaviconICO(),
		OnOpen:  func() { web.OpenBrowser(accessURL) },
		OnQuit:  runCancel,
	})
	runCancel()

	srvErr := <-srvErrCh
	if trayErr != nil {
		logger.Error("系统托盘运行异常: %v", trayErr)
		tray.ShowError("EasyDeploy 托盘异常", trayErr.Error())
		return 1
	}
	if srvErr != nil {
		logger.Error("Web 控制台运行异常: %v", srvErr)
		return 1
	}
	return 0
}

func runCLI(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var (
		envID      string
		presetID   string
		maxWorkers int
		wsDir      string
	)
	fs.StringVar(&envID, "e", "", "目标环境 ID")
	fs.StringVar(&presetID, "p", "", "常用组合 ID")
	fs.IntVar(&maxWorkers, "j", config.DefaultMaxWorkers, "最大并发数")
	fs.StringVar(&wsDir, "d", config.DefaultWorkspaceDir, "环境数据目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	wsDir = config.ResolveWorkspaceDir(wsDir)
	if envID == "" {
		if st, err := config.LoadSettings(wsDir); err == nil && st != nil && st.ActiveEnv != "" {
			envID = st.ActiveEnv
		} else {
			envID = config.DefaultEnvID
		}
	}

	envPath, err := config.GetEnvPath(wsDir, envID)
	if err != nil {
		logger.Error("%v", err)
		return 1
	}
	cfg, err := config.LoadEnvConfig(envPath)
	if err != nil {
		logger.Error("加载环境配置失败: %v", err)
		return 1
	}

	var stages [][]deployer.PlanTask
	targets := fs.Args()

	if strings.TrimSpace(presetID) != "" {
		preset := cfg.FindPreset(presetID)
		if preset == nil {
			logger.Error("未找到组合 %q", presetID)
			return 1
		}
		for _, st := range preset.Stages {
			pts, ok := resolveCLITasks(cfg, st.TaskIDs)
			if !ok {
				return 1
			}
			if len(pts) > 0 {
				stages = append(stages, pts)
			}
		}
	} else {
		var wanted []string
		if len(targets) > 0 {
			wanted = targets
		} else {
			for _, t := range cfg.Tasks {
				wanted = append(wanted, t.ID)
			}
		}
		pts, ok := resolveCLITasks(cfg, wanted)
		if !ok {
			return 1
		}
		if len(pts) > 0 {
			stages = append(stages, pts)
		}
	}

	if len(stages) == 0 {
		logger.Error("当前环境 %q 没有可执行的发布任务", envID)
		return 1
	}

	plan := &deployer.RunPlan{
		RunID:      deployer.NewRunID(),
		EnvID:      envID,
		EnvName:    cfg.Meta.Name,
		Stages:     stages,
		MaxWorkers: maxWorkers,
	}

	rec, err := deployer.ExecutePlan(ctx, plan)
	if err != nil {
		logger.Error("发布执行异常: %v", err)
		return 1
	}

	printSummary(rec)
	if rec.Status != deployer.StatusSuccess {
		return 1
	}
	return 0
}

func resolveCLITasks(cfg *config.EnvConfig, selectors []string) ([]deployer.PlanTask, bool) {
	pts := make([]deployer.PlanTask, 0, len(selectors))
	for _, sel := range selectors {
		var found *config.TaskConfig
		for i := range cfg.Tasks {
			if cfg.Tasks[i].ID == sel || strings.EqualFold(cfg.Tasks[i].Name, sel) {
				found = &cfg.Tasks[i]
				break
			}
		}
		if found == nil {
			logger.Error("未找到任务 %q", sel)
			return nil, false
		}
		srvs := make([]config.ServerConfig, 0, len(found.ServerIDs))
		for _, sid := range found.ServerIDs {
			srv := cfg.FindServer(sid)
			if srv == nil {
				logger.Error("任务 %q 引用的服务器 %q 不存在", found.Name, sid)
				return nil, false
			}
			if strings.TrimSpace(srv.Password) == "" && strings.TrimSpace(srv.PrivateKeyPath) == "" {
				logger.Error("服务器 %q 未配置登录密码或私钥", srv.Name)
				return nil, false
			}
			srvs = append(srvs, *srv)
		}
		pts = append(pts, deployer.PlanTask{Task: *found, Servers: srvs})
	}
	return pts, true
}

func printSummary(rec *deployer.RunRecord) {
	fmt.Println("\n------------------------------------------------------------")
	fmt.Printf("发布汇总 #%s | 环境: %s | 状态: %s | 耗时: %dms\n", rec.ID, rec.EnvName, rec.Status, rec.DurationMs)
	fmt.Println("------------------------------------------------------------")
	for _, n := range rec.Nodes {
		target := n.ServerName
		if target == "" {
			target = "本机控制端"
		}
		fmt.Printf("  %-18s %-18s %-8s %6dms  %s\n", n.TaskName, target, n.Status, n.DurationMs, n.Error)
	}
	fmt.Println("------------------------------------------------------------")
}

func listCLI(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var envID, wsDir string
	fs.StringVar(&envID, "e", "", "环境 ID")
	fs.StringVar(&wsDir, "d", config.DefaultWorkspaceDir, "环境数据目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	wsDir = config.ResolveWorkspaceDir(wsDir)
	envs, err := config.ListEnvs(wsDir)
	if err != nil {
		logger.Error("读取环境列表失败: %v", err)
		return 1
	}
	fmt.Printf("环境列表 (%d):\n", len(envs))
	for _, e := range envs {
		fmt.Printf("  - %-12s [%s] %s (服务器:%d, 任务:%d)\n", e.ID, e.Level, e.Name, e.ServerCount, e.TaskCount)
	}
	if envID != "" {
		p, err := config.GetEnvPath(wsDir, envID)
		if err != nil {
			logger.Error("%v", err)
			return 1
		}
		cfg, err := config.LoadRawEnvConfig(p)
		if err != nil {
			logger.Error("%v", err)
			return 1
		}
		fmt.Printf("\n环境 %q 任务 (%d):\n", cfg.Meta.Name, len(cfg.Tasks))
		for _, t := range cfg.Tasks {
			fmt.Printf("  - %-16s [%s] 绑定 %d 台服务器 · %d 个步骤\n", t.Name, t.Category, len(t.ServerIDs), len(t.Steps))
		}
	}
	return 0
}
