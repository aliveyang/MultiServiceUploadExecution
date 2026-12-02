package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

//go:embed static
var staticFiles embed.FS

const devStaticDir = "web/static"

type noCacheFileServer struct{ inner http.Handler }

func (s noCacheFileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	s.inner.ServeHTTP(w, r)
}

func newStaticHandler(devDir string, devEnabled bool) (http.Handler, error) {
	if devEnabled {
		if st, err := os.Stat(devDir); err == nil && st.IsDir() {
			logger.System("开发模式已启用：前端静态资源直接读取磁盘 (%s)，刷新即生效", devDir)
			return noCacheFileServer{http.FileServer(http.Dir(devDir))}, nil
		}
	}
	subFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("加载内嵌静态资源失败: %w", err)
	}
	return http.FileServer(http.FS(subFS)), nil
}

// Server Web 控制台服务（装配路由、生命周期、防重入锁与当前运行态快照）
type Server struct {
	workspaceDir string
	currentEnv   string
	envMu        sync.RWMutex
	addr         string
	isDeploying  atomic.Bool
	deployMu     sync.Mutex
	deployCancel context.CancelFunc

	runMu       sync.RWMutex
	currentRun  *deployer.RunRecord
	currentLogs map[string][]deployer.StepLogPayload

	history    *historyStore
	settingsMu sync.RWMutex
	config.Settings
}

// NewServer 创建 Web 控制台服务，并自动确保环境目录与默认环境就绪
func NewServer(addr, workspaceDir string) *Server {
	wsDir := config.ResolveWorkspaceDir(workspaceDir)
	_ = config.EnsureWorkspaceDir(wsDir)

	s := &Server{
		addr:         addr,
		workspaceDir: wsDir,
		currentEnv:   config.DefaultEnvID,
		currentLogs:  make(map[string][]deployer.StepLogPayload),
	}
	s.history = newHistoryStore(func() string { return s.workspaceDir })

	if st, err := config.LoadSettings(wsDir); err == nil && st != nil {
		s.Settings = *st
		if config.IsValidEnvID(st.ActiveEnv) {
			if _, statErr := os.Stat(filepath.Join(wsDir, st.ActiveEnv+".json")); statErr == nil {
				s.currentEnv = st.ActiveEnv
			}
		}
	}
	if _, err := os.Stat(filepath.Join(wsDir, s.currentEnv+".json")); err != nil {
		if envs, lErr := config.ListEnvs(wsDir); lErr == nil && len(envs) > 0 {
			s.currentEnv = envs[0].ID
		}
	}
	return s
}

// SetCurrentEnv 设置当前活动环境 ID
func (s *Server) SetCurrentEnv(envID string) {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if config.IsValidEnvID(envID) {
		s.currentEnv = envID
	}
}

func (s *Server) getCurrentEnv() string {
	s.envMu.RLock()
	defer s.envMu.RUnlock()
	if s.currentEnv == "" {
		return config.DefaultEnvID
	}
	return s.currentEnv
}

func (s *Server) resolveEnvPath(r *http.Request) (string, string) {
	envID := ""
	if r != nil {
		envID = strings.TrimSpace(r.URL.Query().Get("env"))
		if envID == "" {
			envID = strings.TrimSpace(r.Header.Get("X-Env-ID"))
		}
	}
	if envID == "" || !config.IsValidEnvID(envID) {
		envID = s.getCurrentEnv()
	}
	p, err := config.GetEnvPath(s.workspaceDir, envID)
	if err != nil {
		p, _ = config.GetEnvPath(s.workspaceDir, config.DefaultEnvID)
		return p, config.DefaultEnvID
	}
	return p, envID
}

// checkLocalOrigin 校验 Origin / Referer 是否来自本地回环地址，防止跨站请求伪造 (CSRF)
func checkLocalOrigin(r *http.Request) bool {
	isLoopbackURL := func(raw string) bool {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return false
		}
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost" || h == "::1"
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return isLoopbackURL(origin)
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return isLoopbackURL(referer)
	}
	return true
}

func csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodDelete, http.MethodPut, http.MethodPatch:
			if !checkLocalOrigin(r) {
				http.Error(w, "Forbidden: Cross-origin request rejected (CSRF protection)", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Handler 装配路由与全局 CSRF 中间件
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	fileServer, err := newStaticHandler(devStaticDir, os.Getenv("DEPLOY_DEV") == "1")
	if err == nil {
		mux.Handle("/", fileServer)
	}

	// 环境与配置管理
	mux.HandleFunc("GET /api/envs", s.handleListEnvs)
	mux.HandleFunc("POST /api/envs", s.handleCreateEnv)
	mux.HandleFunc("PUT /api/envs/{id}", s.handleUpdateEnvMeta)
	mux.HandleFunc("DELETE /api/envs/{id}", s.handleDeleteEnv)
	mux.HandleFunc("POST /api/envs/{id}/select", s.handleSelectEnv)

	mux.HandleFunc("GET /api/env", s.handleGetEnv)
	mux.HandleFunc("PUT /api/env", s.handleSaveEnv)
	mux.HandleFunc("GET /api/env/export", s.handleExportEnv)
	mux.HandleFunc("POST /api/env/import", s.handleImportEnv)

	// 服务器测通与密钥库
	mux.HandleFunc("POST /api/servers/test", s.handleTestServer)
	mux.HandleFunc("/api/keys", s.handleKeys)

	// 本地项目智能扫描识别
	mux.HandleFunc("POST /api/project/detect", s.handleProjectDetect)

	// 发布执行、重试、中止与状态流
	mux.HandleFunc("POST /api/deploy", s.handleDeploy)
	mux.HandleFunc("POST /api/deploy/retry", s.handleDeployRetry)
	mux.HandleFunc("POST /api/deploy/cancel", s.handleDeployCancel)
	mux.HandleFunc("GET /api/deploy/current", s.handleDeployCurrent)
	mux.HandleFunc("GET /api/deploy/events", s.handleSSE)

	// 发布历史与设置、系统对话框
	mux.HandleFunc("GET /api/history", s.handleHistoryList)
	mux.HandleFunc("GET /api/history/{id}", s.handleHistoryDetail)
	mux.HandleFunc("POST /api/system/pick-path", s.handlePickPath)
	mux.HandleFunc("/api/settings", s.handleSettings)

	return csrfMiddleware(mux)
}

// StartContext 启动 HTTP 服务，支持外部 Context 优雅停机
func (s *Server) StartContext(ctx context.Context, autoOpen bool) error {
	logger.OnLog = func(line string) {
		hub.Broadcast(line)
	}

	handler := s.Handler()
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("监听地址 %s 失败: %w", s.addr, err)
	}

	actualAddr := listener.Addr().String()
	accessURL := fmt.Sprintf("http://localhost:%d", listener.Addr().(*net.TCPAddr).Port)
	logger.Success("发布台已在本地启动: %s (监听 %s)", accessURL, actualAddr)

	if autoOpen {
		go openBrowser(accessURL)
	}

	httpSrv := &http.Server{Handler: handler}
	go func() {
		<-ctx.Done()
		s.deployMu.Lock()
		if s.deployCancel != nil {
			s.deployCancel()
		}
		s.deployMu.Unlock()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	err = httpSrv.Serve(listener)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
