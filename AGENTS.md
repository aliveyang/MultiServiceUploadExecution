# MultiServiceUploadExecution 智能体工作指南 (Workspace Guidelines · v3.0)

本文档为在 `MultiServiceUploadExecution` (EasyDeploy) 仓库中工作的 AI 智能体提供架构边界、硬性红线与验证规范。

## 1. 模块边界与目录结构

```text
MultiServiceUploadExecution/
├── main.go                    # 入口：默认启动托盘 + Web 控制台；支持 web / run / version / help
├── cli_run.go                 # 无头 CLI 发布与 -preflight 预检（共享环境文件锁与历史归档）
├── config/                    # 环境配置 (EnvConfig)、凭据隔离 (secrets.json)、多环境管理、设置与模板
│   ├── config.go              # EnvConfig/ServerConfig/TaskConfig/StepConfig、脱敏/合并/导出、高危路径拦截
│   ├── secrets.go             # workspaces/<env>.secrets.json 隔离、自动 .gitignore 与 SecretRedactor
│   ├── lock_windows.go / lock_unix.go # 跨进程环境级部署文件锁（Web 与 CLI 互斥）
│   ├── vars.go                # ${VAR} 模板渲染与内置上下文变量
│   ├── templates.go           # TaskTemplate 加载、校验、默认模板与原子落盘
│   ├── workspace.go           # 多环境列表、克隆、删除保护与 ID 校验
│   ├── settings.go            # maxWorkers / maxPerServer / listenAddr / autoOpen / activeEnv / theme
│   └── *_test.go
├── deployer/                  # 自由积木步骤流执行引擎与全栈运维核心
│   ├── engine.go              # 波次串行+熔断、单机+全局双信号量限流、金丝雀、重试与无损回滚
│   ├── events.go              # RunRecord / NodeRecord / StepRecord / BackupRecord 结构化事件模型
│   ├── executor.go            # 本地工作目录执行 (Windows UTF-8/GBK 兜底) 与 SSH/跳板机/指纹校验
│   ├── sftp_uploader.go       # SFTP 上传、硬链接/覆盖安全备份、无损可逆回滚、停滞超时与 SHA256 增量
│   ├── health.go              # SSH 隧道 → 直连 → 远端 Shell 三级 TCP / HTTP 健康检查
│   ├── preflight.go           # 批量巡检与发布前预检（含敏感值脱敏预览）
│   ├── remote_env.go          # 远端用户级环境变量托管与多机同步
│   └── *_test.go
├── logger/                    # 线程安全日志器（锁外触发 OnLog 回调）
├── tray/                      # Windows 系统托盘与控制台窗口管理
└── web/                       # 内置可视化控制台服务 (默认 127.0.0.1:8080 + Token/CSRF + SSE)
    ├── server.go              # 装配层、embed.FS、启动级随机 Token 注入与安全中间件、atomic.Bool 防重入
    ├── env_handlers.go        # /api/envs、/api/env（含 Revision 乐观锁）、脱敏导出/导入、跨环境同步
    ├── templates.go           # /api/templates、/api/templates/reset 自定义任务模板管理
    ├── deploy_api.go          # /api/deploy、/api/deploy/retry、/api/deploy/rollback、/api/deploy/preflight、测通
    ├── server_env_api.go      # /api/servers/env/* 远端用户环境变量管理与批量同步
    ├── ring_log.go            # 固定容量 O(1) 节点日志环形队列
    ├── history.go             # 批次记录与节点隔离日志归档（持锁期严禁调用 logger）
    ├── settings.go            # 运行时设置读写与 409 保护
    ├── sse.go                 # 4096 条断线重放缓冲与 1024 队列
    ├── system*.go             # 原生目录选择器与浏览器唤起
    ├── *_test.go
    └── static/                # 零构建链原生浅色/暗色前端（index.html + css/* + js/*）
```

## 2. 不可违背的架构红线

1. **纯 Go 零依赖**：保持 `CGO_ENABLED=0` 静态编译，仅使用标准库及 `go.mod` 中现有纯 Go 驱动。
2. **前端零构建链**：`web/static/` 为原生 HTML5/CSS3/ES6+ ES Modules，由 `embed.FS` 原样嵌入，严禁引入 Node/npm/Vite/Webpack。
3. **Context 全链路穿透与零僵尸进程**：本地命令、SSH、SFTP 字节流复制、健康检查与流式运维日志必须监听 `ctx.Done()`，客户端断开须立即终止远端进程。
4. **并发 Worker Pool 限流**：经由单机信号量 + 全局 Worker Pool 信号量（默认 10）双层控制并发。
5. **Web 默认回环与安全纵深**：默认绑定 `127.0.0.1:8080`；全局安全中间件校验回环 Origin/Referer + 启动级随机 `X-EasyDeploy-Token`；`atomic.Bool` + 跨进程文件锁防并发发布冲突（409）；SSE 队列缓冲 $\ge 1024$ 且禁止全开放 CORS。
6. **高危路径防误删/误备份**：`CleanRemote`、`BackupRemote` 与 `RestoreBackupContext` 均须经 `config.IsDangerousRemotePath`（POSIX `path.Clean` + `..` 逃逸 + 系统目录黑名单）拦截。
7. **凭据不入主配置与全链路脱敏**：服务器密码/口令与 `SecretVarKeys` 敏感变量独立存于 `workspaces/<env>.secrets.json`（不导出、`.gitignore` 忽略）；支持 `${ENV}` 动态注入；接口返掩码 `******`，日志与预检预览经 `SecretRedactor` 脱敏。
8. **跨平台中文与 POSIX 路径**：Windows 命令强制 `chcp 65001` 与 `decodeConsoleBytes` 转码；远端路径统一使用 `path`。

## 3. 验证门禁

```powershell
gofmt -l .
go vet ./...
go test -v -tags=nethttpomithttp2 ./...
$env:CGO_ENABLED="0"; go build -trimpath -buildvcs=false -tags=nethttpomithttp2 -ldflags="-s -w -H=windowsgui" -o deploy.exe .; Remove-Item Env:CGO_ENABLED
```
