# EasyDeploy · 内网多服务发布台 (v2.0)

零依赖、单二进制、开箱即用的轻量可视化发布台，专为研发日常内网发版（Java / Maven JAR、前端静态站点、Docker Compose 与远程脚本）而设计。

## 核心特点

- **极简概念**：只有「环境」×「服务器池」×「发布任务」3 个直觉对象，无需手写 JSON，更无需记忆复杂运维术语。
- **可自定义任务模板**：内置 Java / 前端 / 容器 / 脚本标准模板，支持直接在界面编辑修改、添加自定义模板、将现有任务「存为模板」以及一键恢复默认模板。
- **自由积木步骤流**：4 种原子积木（`本地命令` / `上传文件` / `远端命令` / `健康检查`），支持工作目录、产物通配符（如 `target/*.jar`）、上传前自动备份旧版本 (`.bak`)、拖拽排序、失败兜底命令与 TCP/HTTP 探活。
- **即时保存与发前微调**：所有修改防抖自动落盘；点击发布弹出确认抽屉，支持本次临时跳过打包或剔除某台服务器（不污染原配置）；生产环境顶栏与抽屉带红色强警示。
- **实时节点进度与隔离日志**：展示 `任务 → 服务器 → 步骤` 进度树与大文件上传速率，点击任一节点看纯净日志，失败后一键「仅重试失败节点」。
- **纯 Go 单文件交付**：`CGO_ENABLED=0` 静态编译，原生 HTML/CSS/JS（零 Node/构建链）由 `embed.FS` 内嵌打包。

## 快速开始

```bash
# 1. 构建 Windows 无黑框单文件二进制
CGO_ENABLED=0 go build -trimpath -buildvcs=false -tags=nethttpomithttp2 -ldflags="-s -w -H=windowsgui" -o deploy.exe .

# 2. 双击或直接运行（在系统托盘后台启动并打开控制台 http://127.0.0.1:8080）
./deploy.exe

# 3. 命令行参数查看与前台模式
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
