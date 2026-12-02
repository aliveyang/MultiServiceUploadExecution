# MultiServiceUploadExecution 智能体工作指南 (Workspace Guidelines · v2.0)

本文档为在 `MultiServiceUploadExecution` (EasyDeploy v2.0) 仓库中工作的 AI 智能体提供架构边界、硬性红线与验证规范。

## 1. 模块边界与目录结构

```text
MultiServiceUploadExecution/
├── main.go                    # 入口：默认启动 Web 控制台；子命令 run / list / version
├── config/                    # v2 环境配置 (EnvConfig)、环境管理 (workspaces/)、设置 (settings.json)
│   ├── config.go              # EnvConfig/ServerConfig/TaskConfig/StepConfig、脱敏/合并/导出、高危路径拦截
│   ├── workspace.go           # 多环境列表、克隆、删除保护与 ID 校验
│   ├── settings.go            # maxWorkers / listenAddr / autoOpen / activeEnv / theme
│   └── *_test.go
├── deployer/                  # 自由积木步骤流执行引擎
│   ├── engine.go              # 波次串行+熔断、Worker Pool 信号量限流、BuildRetryPlan 失败重试
│   ├── events.go              # RunRecord / NodeRecord / StepRecord 结构化事件模型
│   ├── executor.go            # 本地工作目录执行 (Windows UTF-8/GBK 兜底) 与 SSH/指纹校验
│   ├── sftp_uploader.go       # SFTP 通配符上传、远端自动备份 (.bak)、高危路径阻断、字节进度回调
│   ├── health.go              # 通过 SSH 隧道或直连执行 TCP / HTTP 健康检查
│   ├── sshkey.go              # SSH 私钥算法与 SHA256 指纹解析
│   └── *_test.go
├── logger/                    # 线程安全日志器（锁外触发 OnLog 回调）
├── web/                       # 内置可视化控制台服务 (默认 127.0.0.1:8080 + CSRF + SSE + 目录扫描)
│   ├── server.go              # 装配层、embed.FS、全局 csrfMiddleware、atomic.Bool 防重入
│   ├── env_handlers.go        # /api/envs、/api/env、脱敏导出与导入
│   ├── detect.go              # /api/project/detect（仅探测构建标识，绝不读取 .env/凭据）
│   ├── deploy_api.go          # /api/deploy、/api/deploy/retry、/api/deploy/cancel、/api/servers/test
│   ├── history.go             # 批次记录与节点隔离日志归档（持锁期严禁调用 logger）
│   ├── keys.go                # SSH 私钥 0600 隔离存储与元数据展示
│   ├── settings.go            # 运行时设置读写与 409 保护
│   ├── sse.go                 # 4096 条断线重放缓冲与 1024 队列
│   ├── system.go              # 原生目录选择器与浏览器唤起
│   ├── server_test.go
│   └── static/                # 零构建链原生浅色/暗色前端（index.html + css/* + js/*）
└── doc/
    └── AUDIT_REPORT.md        # 历史安全与架构审计记录
```

## 2. 不可违背的架构红线

1. **纯 Go 零依赖**：保持 `CGO_ENABLED=0` 静态编译，仅使用标准库及 `go.mod` 中现有纯 Go 驱动。
2. **前端零构建链**：`web/static/` 为原生 HTML5/CSS3/ES6+ JS，由 `embed.FS` 原样嵌入，严禁引入 Node/npm/Vite/Webpack。
3. **Context 全链路穿透**：本地命令、SSH、SFTP 字节流复制与健康检查必须监听 `ctx.Done()`。
4. **并发 Worker Pool 限流**：经由容量信号量通道（默认 10）控制并发。
5. **Web 默认回环与安全防线**：默认绑定 `127.0.0.1:8080`；全局 `csrfMiddleware` 校验回环 Origin/Referer；`atomic.Bool` 防部署并发重入（冲突 409）；SSE 队列缓冲 $\ge 1024$ 且禁止全开放 CORS。
6. **高危路径防误删/误备份**：`CleanRemote` 与 `BackupRemote` 均须经 `config.IsDangerousRemotePath`（POSIX `path.Clean` + `..` 逃逸 + 系统目录黑名单）拦截。
7. **凭据隔离与脱敏**：支持 `${ENV}` 动态注入；接口返掩码 `******`，导出剥离凭据，私钥文件权限 `0600` 且永不回传明文。
8. **跨平台中文与 POSIX 路径**：Windows 命令强制 `chcp 65001` 与 `decodeConsoleBytes` 转码；远端路径统一使用 `path`。

## 3. 验证门禁

```bash
gofmt -l .
go vet ./...
go test -v ./...
CGO_ENABLED=0 go build -ldflags="-s -w" -o deploy.exe .
```
