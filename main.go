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
var Version = "2.5.0"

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
		case "web":
			os.Exit(startWeb(ctx, args[1:]))
		case "run":
			tray.AttachParentConsoleForCLI()
			os.Exit(runCLI(ctx, args[1:]))
		}
	}

	// 默认行为（无参数双击或带 -web/-addr 等参数）：直接启动可视发布控制台
	os.Exit(startWeb(ctx, args))
}

func printUsage() {
	fmt.Printf("EasyDeploy 内网多服务发布台 v%s\n\n", strings.TrimPrefix(Version, "v"))
	fmt.Println("用法:")
	fmt.Println("  deploy               双击或直接运行：在系统托盘后台启动并打开控制台 (默认 127.0.0.1:8080)")
	fmt.Println("  deploy web [options] 启动 Web 发布控制台")
	fmt.Println("  deploy run [options] 无头 CLI 模式直接执行发布或发布前预检")
	fmt.Println("  deploy version       查看版本信息")
	fmt.Println("\n常用参数:")
	fmt.Println("  -e <env>     指定初始环境标识（默认使用当前活动环境或 default）")
	fmt.Println("  -addr <addr> Web 监听地址（默认 127.0.0.1:8080）")
	fmt.Println("  -d <dir>     工作空间目录（默认 workspaces）")
	fmt.Println("  -no-tray     禁用系统托盘模式，仅在前台控制台运行")
	fmt.Println("\nCLI 发布参数 (deploy run):")
	fmt.Println("  -p <preset>  按常用组合 ID 执行多波次发布")
	fmt.Println("  -t <t1,t2>   按逗号分隔的任务 ID 列表执行")
	fmt.Println("  -strategy    覆盖多机发布策略 (parallel | rolling | canary)")
	fmt.Println("  -note        附加发布备注说明")
	fmt.Println("  -preflight   仅执行发布前预检并输出报告，不实际发布")
	fmt.Println("  -yes         生产环境发布确认标志")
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

	addrExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "addr" {
			addrExplicit = true
		}
	})

	wsDir = config.ResolveWorkspaceDir(wsDir)
	_ = config.EnsureWorkspaceDir(wsDir)

	autoOpen := os.Getenv("DEPLOY_NO_OPEN") != "1"
	if st, err := config.LoadSettings(wsDir); err == nil && st != nil {
		if !addrExplicit && strings.TrimSpace(st.ListenAddr) != "" {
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

	srv.OnRunFinished = func(rec *deployer.RunRecord) {
		if rec == nil {
			return
		}
		if st, err := config.LoadSettings(wsDir); err == nil && st != nil && !st.EffectiveDesktopNotify() {
			return
		}
		title := fmt.Sprintf("EasyDeploy · %s", rec.EnvName)
		isErr := rec.Status != deployer.StatusSuccess
		msg := fmt.Sprintf("批次 #%s 完成：成功 %d / %d（耗时 %.1fs）",
			rec.ID, rec.SuccessNodes, rec.TotalNodes, float64(rec.DurationMs)/1000.0)
		if rec.Status == deployer.StatusFailed {
			msg = fmt.Sprintf("批次 #%s 存在失败节点：成功 %d / 失败 %d", rec.ID, rec.SuccessNodes, rec.FailedNodes)
		} else if rec.Status == deployer.StatusCanceled {
			msg = fmt.Sprintf("批次 #%s 已中止", rec.ID)
		}
		tray.Notify(title, msg, isErr)
	}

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
