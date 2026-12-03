package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TemplatesFileName 自定义发布任务模板文件名（存放于工作空间根目录）
const TemplatesFileName = "templates.json"

// ErrInvalidTemplate 表示模板校验失败（供 HTTP 层映射为 400 Bad Request）
var ErrInvalidTemplate = errors.New("invalid task template")

// TaskTemplate 可修改、可自定义的发布任务模板
type TaskTemplate struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Category    string       `json:"category,omitempty"`    // java | web | docker | script
	DefaultName string       `json:"defaultName,omitempty"` // 基于模板创建任务时的默认任务名
	WorkDir     string       `json:"workDir,omitempty"`
	Steps       []StepConfig `json:"steps"`
}

type templatesFile struct {
	Templates []TaskTemplate `json:"templates"`
}

func boolPtr(v bool) *bool {
	return &v
}

// TemplatesPath 解析 templates.json 文件路径
func TemplatesPath(wsDir string) string {
	wsDir = ResolveWorkspaceDir(wsDir)
	return filepath.Join(wsDir, TemplatesFileName)
}

// DefaultTaskTemplates 返回内置的 4 个标准发布任务模板
func DefaultTaskTemplates() []TaskTemplate {
	return []TaskTemplate{
		{
			ID:          "tpl-java",
			Name:        "Java / Maven 服务",
			Description: "Maven 打包 → 备份并上传 JAR → 重启 → 健康检查",
			Category:    CategoryJava,
			DefaultName: "java-service",
			Steps: []StepConfig{
				{ID: "st-1", Type: StepLocalCmd, Name: "Maven 打包", Command: "mvn clean package -DskipTests", RunOnce: boolPtr(true)},
				{ID: "st-2", Type: StepUpload, Name: "上传 JAR 包", LocalPath: "target/*.jar", RemotePath: "/opt/apps/java-service/", BackupRemote: true},
				{ID: "st-3", Type: StepRemoteCmd, Name: "重启 Java 服务", Command: "cd /opt/apps/java-service || exit 1\nPIDS=$(pgrep -f '[j]ava.*java-service.*\\.jar' 2>/dev/null | grep -v -E \"^($$|$PPID)$\" || true)\nif [ -n \"$PIDS\" ]; then\n  kill $PIDS 2>/dev/null || true\n  for i in $(seq 1 15); do\n    ALIVE=\"\"\n    for p in $PIDS; do\n      kill -0 \"$p\" 2>/dev/null && ALIVE=\"$ALIVE $p\"\n    done\n    [ -z \"$ALIVE\" ] && break\n    sleep 1\n  done\n  ALIVE=\"\"\n  for p in $PIDS; do\n    kill -0 \"$p\" 2>/dev/null && ALIVE=\"$ALIVE $p\"\n  done\n  [ -n \"$ALIVE\" ] && kill -9 $ALIVE 2>/dev/null || true\nfi\nset -- $(ls -1t *.jar 2>/dev/null | grep -v '^original-' || true)\nJAR=\"$1\"\n[ -n \"$JAR\" ] && [ -f \"$JAR\" ] || { echo \"未找到可启动的 JAR\" >&2; exit 1; }\nif command -v setsid >/dev/null 2>&1; then\n  setsid nohup java -jar \"$JAR\" </dev/null > app.log 2>&1 &\nelse\n  nohup java -jar \"$JAR\" </dev/null > app.log 2>&1 &\nfi\nPID=$!\nsleep 1\nkill -0 \"$PID\" 2>/dev/null || { tail -n 30 app.log >&2; exit 1; }"},
				{ID: "st-4", Type: StepHealthCheck, Name: "端口健康检查", CheckMode: "tcp", CheckPort: 8080, TimeoutSec: 60, IntervalSec: 2},
			},
		},
		{
			ID:          "tpl-web",
			Name:        "前端静态站点",
			Description: "npm build → 备份并清空目录传 dist → 重载 Nginx",
			Category:    CategoryWeb,
			DefaultName: "web-frontend",
			Steps: []StepConfig{
				{ID: "st-1", Type: StepLocalCmd, Name: "前端打包", Command: "npm run build", RunOnce: boolPtr(true)},
				{ID: "st-2", Type: StepUpload, Name: "上传静态站点", LocalPath: "dist", RemotePath: "/var/www/web-frontend", Exclude: []string{".DS_Store", "*.map"}, CleanRemote: true, BackupRemote: true},
				{ID: "st-3", Type: StepRemoteCmd, Name: "重载 Nginx", Command: "nginx -s reload || true"},
			},
		},
		{
			ID:          "tpl-docker",
			Name:        "Docker Compose",
			Description: "同步目录 → docker compose up -d --build",
			Category:    CategoryDocker,
			DefaultName: "docker-app",
			Steps: []StepConfig{
				{ID: "st-1", Type: StepUpload, Name: "同步代码与 Dockerfile", LocalPath: ".", RemotePath: "/opt/docker/docker-app", Exclude: []string{".git", "node_modules", "logs"}},
				{ID: "st-2", Type: StepRemoteCmd, Name: "重建并启动容器", Command: "cd /opt/docker/docker-app && docker compose up -d --build"},
			},
		},
		{
			ID:          "tpl-script",
			Name:        "纯远端脚本",
			Description: "直接在选定服务器上执行命令或维护脚本",
			Category:    CategoryScript,
			DefaultName: "remote-script",
			Steps: []StepConfig{
				{ID: "st-1", Type: StepRemoteCmd, Name: "执行远端脚本", Command: `echo "hello deploy"`},
			},
		},
	}
}

// ValidateTaskTemplates 校验并规范化任务模板列表（复用步骤及高危路径拦截校验）
func ValidateTaskTemplates(templates []TaskTemplate) error {
	seen := make(map[string]bool, len(templates))
	for i := range templates {
		tpl := &templates[i]
		tpl.ID = strings.TrimSpace(tpl.ID)
		if tpl.ID == "" {
			tpl.ID = fmt.Sprintf("tpl-%d", i+1)
		}
		if seen[tpl.ID] {
			return fmt.Errorf("%w: 模板 ID 重复：%q", ErrInvalidTemplate, tpl.ID)
		}
		seen[tpl.ID] = true

		tpl.Name = strings.TrimSpace(tpl.Name)
		if tpl.Name == "" {
			tpl.Name = fmt.Sprintf("模板-%d", i+1)
		}
		tpl.Description = strings.TrimSpace(tpl.Description)
		tpl.DefaultName = strings.TrimSpace(tpl.DefaultName)
		tpl.WorkDir = strings.TrimSpace(tpl.WorkDir)
		tpl.Category = normalizeCategory(tpl.Category)
		if tpl.Steps == nil {
			tpl.Steps = []StepConfig{}
		}
		if err := validateSteps(tpl.Name, tpl.Steps); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidTemplate, err)
		}
	}
	return nil
}

// LoadTaskTemplates 读取任务模板配置；文件不存在时返回内置默认模板
func LoadTaskTemplates(wsDir string) ([]TaskTemplate, error) {
	data, err := os.ReadFile(TemplatesPath(wsDir))
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultTaskTemplates(), nil
		}
		return nil, fmt.Errorf("读取任务模板文件失败: %w", err)
	}

	var file templatesFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("解析任务模板文件失败: %w", err)
	}
	if file.Templates == nil {
		file.Templates = []TaskTemplate{}
	}
	if err := ValidateTaskTemplates(file.Templates); err != nil {
		return nil, err
	}
	return file.Templates, nil
}

// SaveTaskTemplates 校验并通过临时文件原子写入任务模板到 templates.json
func SaveTaskTemplates(wsDir string, templates []TaskTemplate) error {
	if templates == nil {
		templates = []TaskTemplate{}
	}
	if err := ValidateTaskTemplates(templates); err != nil {
		return err
	}
	return writeJSONAtomic(TemplatesPath(wsDir), ".templates-*.tmp", templatesFile{Templates: templates})
}
