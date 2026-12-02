package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"multi-service-deploy/config"
)

type detectedProject struct {
	SuggestedName string            `json:"suggestedName"`
	Category      string            `json:"category"`
	Marker        string            `json:"marker"`
	WorkDir       string            `json:"workDir"`
	Task          config.TaskConfig `json:"task"`
}

func (s *Server) handleProjectDetect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" {
		writeJSONError(w, http.StatusBadRequest, "请提供项目目录路径")
		return
	}

	cleanDir := filepath.Clean(rawPath)
	fi, err := os.Stat(cleanDir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("目录 %q 不可访问: %v", cleanDir, err))
		return
	}
	if !fi.IsDir() {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("路径 %q 不是文件夹", cleanDir))
		return
	}

	items := make([]detectedProject, 0)
	if single, ok := detectSingleProject(cleanDir); ok {
		items = append(items, single)
	} else {
		// 若所选根目录本身不是单项目，自动扫描其一层子目录（如 ifrs9 工作区下多个子工程）
		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("读取目录失败: %v", err))
			return
		}
		for _, ent := range entries {
			if !ent.IsDir() || shouldSkipScanDir(ent.Name()) {
				continue
			}
			subDir := filepath.Join(cleanDir, ent.Name())
			if proj, ok := detectSingleProject(subDir); ok {
				items = append(items, proj)
			}
		}
		sort.Slice(items, func(i, j int) bool {
			return strings.ToLower(items[i].SuggestedName) < strings.ToLower(items[j].SuggestedName)
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"basePath": cleanDir,
		"projects": items,
	})
}

func shouldSkipScanDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "node_modules", "target", "dist", "build", "logs", "log", "doc", "docs", "worktree":
		return true
	default:
		return false
	}
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// detectSingleProject 仅通过构建标识文件名探测项目类型（严格不读取任何文件内容或 .env 凭据）
func detectSingleProject(dir string) (detectedProject, bool) {
	name := filepath.Base(dir)
	safeID := sanitizeSlug(name)

	// 1. Java / Maven 或 Gradle
	if fileExists(filepath.Join(dir, "pom.xml")) {
		return buildJavaDraft(name, safeID, dir, "pom.xml", "mvn clean package -DskipTests", "target/*.jar"), true
	}
	if fileExists(filepath.Join(dir, "build.gradle")) || fileExists(filepath.Join(dir, "build.gradle.kts")) {
		return buildJavaDraft(name, safeID, dir, "build.gradle", "./gradlew build -x test", "build/libs/*.jar"), true
	}

	// 2. 前端 Node / Web
	if fileExists(filepath.Join(dir, "package.json")) {
		return detectedProject{
			SuggestedName: name,
			Category:      config.CategoryWeb,
			Marker:        "package.json",
			WorkDir:       dir,
			Task: config.TaskConfig{
				ID:        "task-" + safeID,
				Name:      name,
				Category:  config.CategoryWeb,
				WorkDir:   dir,
				ServerIDs: []string{},
				Steps: []config.StepConfig{
					{
						ID:      "step-build",
						Type:    config.StepLocalCmd,
						Name:    "前端打包",
						WorkDir: dir,
						Command: "npm run build",
					},
					{
						ID:           "step-upload",
						Type:         config.StepUpload,
						Name:         "上传静态产物",
						LocalPath:    "dist",
						RemotePath:   "/var/www/" + safeID,
						Exclude:      []string{".DS_Store", "*.map"},
						CleanRemote:  true,
						BackupRemote: true,
					},
					{
						ID:      "step-reload",
						Type:    config.StepRemoteCmd,
						Name:    "重载 Web 服务",
						Command: "nginx -s reload || true",
					},
				},
			},
		}, true
	}

	// 3. Go 服务
	if fileExists(filepath.Join(dir, "go.mod")) {
		return detectedProject{
			SuggestedName: name,
			Category:      config.CategoryScript,
			Marker:        "go.mod",
			WorkDir:       dir,
			Task: config.TaskConfig{
				ID:        "task-" + safeID,
				Name:      name,
				Category:  config.CategoryScript,
				WorkDir:   dir,
				ServerIDs: []string{},
				Steps: []config.StepConfig{
					{
						ID:      "step-build",
						Type:    config.StepLocalCmd,
						Name:    "编译二进制",
						WorkDir: dir,
						Command: "go build -o dist/" + safeID + " .",
					},
					{
						ID:           "step-upload",
						Type:         config.StepUpload,
						Name:         "上传程序",
						LocalPath:    "dist/" + safeID,
						RemotePath:   "/opt/" + safeID + "/",
						BackupRemote: true,
					},
				},
			},
		}, true
	}

	// 4. Docker 项目
	if fileExists(filepath.Join(dir, "Dockerfile")) {
		return detectedProject{
			SuggestedName: name,
			Category:      config.CategoryDocker,
			Marker:        "Dockerfile",
			WorkDir:       dir,
			Task: config.TaskConfig{
				ID:        "task-" + safeID,
				Name:      name,
				Category:  config.CategoryDocker,
				WorkDir:   dir,
				ServerIDs: []string{},
				Steps: []config.StepConfig{
					{
						ID:           "step-upload",
						Type:         config.StepUpload,
						Name:         "同步构建目录",
						LocalPath:    ".",
						RemotePath:   "/opt/docker/" + safeID,
						Exclude:      []string{".git", "node_modules", "logs"},
						BackupRemote: false,
					},
					{
						ID:      "step-restart",
						Type:    config.StepRemoteCmd,
						Name:    "重建并启动容器",
						Command: fmt.Sprintf("cd /opt/docker/%s && docker compose up -d --build", safeID),
					},
				},
			},
		}, true
	}

	return detectedProject{}, false
}

func buildJavaDraft(name, safeID, dir, marker, buildCmd, artifactGlob string) detectedProject {
	remoteDir := "/opt/apps/" + safeID
	return detectedProject{
		SuggestedName: name,
		Category:      config.CategoryJava,
		Marker:        marker,
		WorkDir:       dir,
		Task: config.TaskConfig{
			ID:        "task-" + safeID,
			Name:      name,
			Category:  config.CategoryJava,
			WorkDir:   dir,
			ServerIDs: []string{},
			Steps: []config.StepConfig{
				{
					ID:      "step-build",
					Type:    config.StepLocalCmd,
					Name:    "Maven 打包",
					WorkDir: dir,
					Command: buildCmd,
				},
				{
					ID:           "step-upload",
					Type:         config.StepUpload,
					Name:         "上传 JAR 包",
					LocalPath:    artifactGlob,
					RemotePath:   remoteDir + "/",
					BackupRemote: true,
				},
				{
					ID:      "step-restart",
					Type:    config.StepRemoteCmd,
					Name:    "重启 Java 服务",
					Command: fmt.Sprintf("cd %s && pkill -f '%s.*\\.jar' || true && nohup java -jar %s/*.jar > app.log 2>&1 &", remoteDir, safeID, remoteDir),
				},
				{
					ID:          "step-health",
					Type:        config.StepHealthCheck,
					Name:        "端口健康检查",
					CheckMode:   "tcp",
					CheckPort:   8080,
					TimeoutSec:  60,
					IntervalSec: 2,
				},
			},
		},
	}
}

func sanitizeSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "app"
	}
	return res
}
