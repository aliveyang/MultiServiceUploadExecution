package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var templateVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// RenderTemplate 展开文本中的 ${VAR} 占位符；仅替换 vars 中已定义的键，未定义占位符原样保留（避免误伤远端 Shell 变量）
func RenderTemplate(raw string, vars map[string]string) string {
	if raw == "" || len(vars) == 0 || !strings.Contains(raw, "${") {
		return raw
	}
	return templateVarPattern.ReplaceAllStringFunc(raw, func(match string) string {
		name := match[2 : len(match)-1]
		if val, ok := vars[name]; ok {
			return val
		}
		return match
	})
}

// BuildStepVars 合并环境自定义变量与本次执行节点的内置上下文变量
func BuildStepVars(envID, envName, envLevel string, envVars map[string]string, task TaskConfig, srv *ServerConfig, runID string) map[string]string {
	out := make(map[string]string, len(envVars)+12)
	for k, v := range envVars {
		tk := strings.TrimSpace(k)
		if tk != "" {
			out[tk] = v
		}
	}
	out["ENV_ID"] = envID
	out["ENV_NAME"] = envName
	out["ENV_LEVEL"] = envLevel
	out["TASK_ID"] = task.ID
	out["TASK_NAME"] = task.Name
	out["RUN_ID"] = runID
	if srv != nil && (srv.ID != "" || srv.Host != "") {
		port := srv.Port
		if port <= 0 {
			port = 22
		}
		out["SERVER_ID"] = srv.ID
		out["SERVER_NAME"] = srv.Name
		out["SERVER_HOST"] = srv.Host
		out["SERVER_PORT"] = fmt.Sprintf("%d", port)
		out["SERVER_USER"] = srv.Username
	}
	return out
}

func isHomeAnchoredPath(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

// ResolveWorkDir 按“步骤目录 > 任务目录 > 本机工作区根目录”优先级解析绝对/相对本地工作目录
func ResolveWorkDir(workspaceRoot, taskWorkDir, stepWorkDir string) string {
	ws := strings.TrimSpace(workspaceRoot)
	tw := strings.TrimSpace(taskWorkDir)
	sw := strings.TrimSpace(stepWorkDir)

	var base string
	if tw != "" {
		if filepath.IsAbs(tw) || isHomeAnchoredPath(tw) || ws == "" {
			base = tw
		} else {
			base = filepath.Join(ws, tw)
		}
	} else {
		base = ws
	}

	if sw == "" {
		return base
	}
	if filepath.IsAbs(sw) || isHomeAnchoredPath(sw) || base == "" {
		return sw
	}
	return filepath.Join(base, sw)
}
