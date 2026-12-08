# EasyDeploy · 内网多服务发布台 (v2.4)

零依赖、单二进制、开箱即用的轻量可视化发布台，专为研发日常内网发版（Java / Maven JAR、前端静态站点、Docker Compose 与远程脚本）而设计。

## 核心特点

- **极简概念**：只有「环境」×「服务器池」×「发布任务」3 个直觉对象，无需手写 JSON，支持环境级变量表（`${KEY}`）与内置上下文变量（`${ENV_NAME}`、`${SERVER_HOST}`、`${TASK_NAME}`、`${RUN_ID}`）。
- **可自定义任务模板**：内置 Java / 前端 / 容器 / 脚本标准模板，支持直接在界面编辑修改、添加自定义模板、将现有任务「存为模板」以及跨环境任务同步。
- **自由积木步骤流**：4 种原子积木（`本地命令` / `上传文件` / `远端命令` / `健康检查`），支持工作目录（可相对本机项目根目录）、产物通配符（`target/*.jar`）、`tar.gz` 压缩打包或增量同步、自动备份轮转（`.bak` 保留最近 N 份）、失败兜底命令与 TCP/HTTP 探活。
- **多机策略与生产护栏**：支持并发全量 / 逐台滚动 / 金丝雀（首台通过后人工确认放行）；`prod` 环境禁止未勾选全量误发且须输入环境确认口令；支持发布前一键预检（SSH/磁盘/目录权限/渲染指令预览）与发布备注归档。
- **实时节点进度、回滚与续跑**：展示 `任务 → 服务器 → 步骤` 进度树、上传速率、隔离日志（`.log` 导出与截断提示），失败后支持「断点续跑（含后续跳过波次）」以及基于备份记录的「一键回滚」。
- **SSH 跳板机与服务器环境变量托管**：支持多跳跳板机链路、一键批量服务器巡检与远端用户级环境变量实时读写管理。
- **纯 Go 单文件 + 无头 CLI**：`CGO_ENABLED=0` 静态编译，原生 HTML/CSS/JS（零 Node/构建链）由 `embed.FS` 内嵌打包；支持 `deploy run` 无头 CLI 与系统托盘/浏览器完成提醒。

## 快速开始

```bash
# 1. 构建 Windows 无黑框单文件二进制
CGO_ENABLED=0 go build -trimpath -buildvcs=false -tags=nethttpomithttp2 -ldflags="-s -w -H=windowsgui" -o deploy.exe .

# 2. 双击或直接运行（在系统托盘后台启动并打开控制台 http://127.0.0.1:8080）
./deploy.exe

# 3. 无头 CLI 直接预检或执行发布
./deploy.exe run -e test -preflight
./deploy.exe run -e prod -p full-stack -note "v2.4.0" -yes

# 4. 命令行参数查看与前台模式
./deploy.exe version
./deploy.exe web -no-tray -addr 127.0.0.1:8080
```

## 开发与测试

```bash
# 代码规范与全量测试
gofmt -l .
go vet ./...
go test -v ./...

# 开发模式（前端改动刷新浏览器即生效）
DEPLOY_DEV=1 DEPLOY_NO_OPEN=1 DEPLOY_NO_TRAY=1 go run . web
```
