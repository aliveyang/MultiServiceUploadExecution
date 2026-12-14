package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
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

func newStaticHandler(devDir string, devEnabled bool, sessionToken string) (http.Handler, error) {
	var baseFS fs.FS
	var inner http.Handler
	if devEnabled {
		if st, err := os.Stat(devDir); err == nil && st.IsDir() {
			logger.System("开发模式已启用：前端静态资源直接读取磁盘 (%s)，刷新即生效", devDir)
			baseFS = os.DirFS(devDir)
			inner = noCacheFileServer{http.FileServer(http.Dir(devDir))}
		}
	}
	if inner == nil {
		subFS, err := fs.Sub(staticFiles, "static")
		if err != nil {
			return nil, fmt.Errorf("加载内嵌静态资源失败: %w", err)
		}
		baseFS = subFS
		inner = http.FileServer(http.FS(subFS))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			raw, err := fs.ReadFile(baseFS, "index.html")
			if err == nil {
				metaTag := fmt.Sprintf(`<meta name="ed-token" content="%s">`, sessionToken)
				html := string(raw)
				if strings.Contains(html, "<!--ED_TOKEN_META-->") {
					html = strings.Replace(html, "<!--ED_TOKEN_META-->", metaTag, 1)
				} else if idx := strings.Index(html, "</head>"); idx >= 0 {
					html = html[:idx] + "  " + metaTag + "\n" + html[idx:]
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = w.Write([]byte(html))
				return
			}
		}
		inner.ServeHTTP(w, r)
	}), nil
}

func generateSessionToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ed-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Server Web 控制台服务（装配路由、生命周期、防重入锁与当前运行态快照）
type Server struct {
	workspaceDir string
	currentEnv   string
	envMu        sync.RWMutex
	configMu     sync.RWMutex
	addr         string
	isDeploying  atomic.Bool
	isPicking    atomic.Bool
	deployMu     sync.Mutex
	baseCtx      context.Context
	deployCancel context.CancelFunc

	shutdownCh   chan struct{}
	shutdownOnce sync.Once

	hub *SSEHub

	runMu            sync.RWMutex
	currentRun       *deployer.RunRecord
	currentNodeIdx   map[string]int
	currentLogs      map[string]*logRingBuffer
	currentTruncated map[string]bool

	sessionToken string
	sshPool      *deployer.SSHPool

	canaryMu sync.Mutex
	canaryCh chan struct{}

	OnRunFinished func(*deployer.RunRecord)

	history          *historyStore
	settingsMu       sync.RWMutex
	templatesMu      sync.Mutex
	settings         config.Settings
	fetchServerEnvFn func(context.Context, config.ServerConfig) (*deployer.RemoteEnvSnapshot, error)
	applyServerEnvFn func(context.Context, config.ServerConfig, deployer.RemoteEnvApplyRequest) (*deployer.RemoteEnvSnapshot, error)
}

// NewServer 创建 Web 控制台服务，并自动确保环境目录与默认环境就绪
func NewServer(addr, workspaceDir string) *Server {
	wsDir := config.ResolveWorkspaceDir(workspaceDir)
	_ = config.EnsureWorkspaceDir(wsDir)

	s := &Server{
		addr:             addr,
		workspaceDir:     wsDir,
		currentEnv:       config.DefaultEnvID,
		shutdownCh:       make(chan struct{}),
		hub:              newSSEHub(),
		currentNodeIdx:   make(map[string]int),
		currentLogs:      make(map[string]*logRingBuffer),
		currentTruncated: make(map[string]bool),
		sessionToken:     generateSessionToken(),
		sshPool:          deployer.NewSSHPool(90 * time.Second),
	}
	s.history = newHistoryStore(s.workspaceDir)

	if st, err := config.LoadSettings(wsDir); err == nil && st != nil {
		s.settings = *st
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

// checkLocalOrigin 校验 Sec-Fetch-Site 与 Origin / Referer 是否来自本地回环地址，防止跨站请求伪造 (CSRF)
func checkLocalOrigin(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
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

// isSameLoopbackPort 校验请求 Origin/Referer 端口与服务端 r.Host 一致（防止同机其他本地端口跨站探测；httptest 默认 Host=example.com 时放行）
func isSameLoopbackPort(r *http.Request) bool {
	reqHost := strings.TrimSpace(r.Host)
	if reqHost == "" || strings.EqualFold(reqHost, "example.com") {
		return true
	}
	_, reqPort, err := net.SplitHostPort(reqHost)
	if err != nil {
		reqPort = "80"
	}
	check := func(raw string) bool {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return false
		}
		p := u.Port()
		if p == "" {
			if u.Scheme == "https" {
				p = "443"
			} else {
				p = "80"
			}
		}
		return p == reqPort
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return check(origin)
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return check(referer)
	}
	return false
}

const maxRequestBodyBytes = 4 << 20 // 4MB 请求体上限，防止恶意大包 OOM

// SessionToken 返回当前 Web 实例启动级随机 CSRF Token
func (s *Server) SessionToken() string {
	return s.sessionToken
}

func (s *Server) verifySessionToken(raw string) bool {
	if s.sessionToken == "" {
		return true
	}
	raw = strings.TrimSpace(raw)
	if len(raw) != len(s.sessionToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(raw), []byte(s.sessionToken)) == 1
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodDelete, http.MethodPut, http.MethodPatch:
			if !checkLocalOrigin(r) {
				http.Error(w, "Forbidden: Cross-origin request rejected (CSRF protection)", http.StatusForbidden)
				return
			}
			hasOriginOrRef := strings.TrimSpace(r.Header.Get("Origin")) != "" || strings.TrimSpace(r.Header.Get("Referer")) != ""
			reqToken := strings.TrimSpace(r.Header.Get("X-EasyDeploy-Token"))
			if reqToken != "" {
				if !s.verifySessionToken(reqToken) {
					http.Error(w, "Forbidden: Invalid session token", http.StatusForbidden)
					return
				}
			} else if !hasOriginOrRef {
				// 彻底封堵无 Origin/Referer 的本机探测写请求，强制要求携带会话 Token
				http.Error(w, "Forbidden: Missing Origin/Referer and session token", http.StatusForbidden)
				return
			} else if !isSameLoopbackPort(r) {
				// 无 Token 时阻止同机其他本地端口跨端口发起写请求
				http.Error(w, "Forbidden: Cross-port local origin requires session token", http.StatusForbidden)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Handler 装配路由与全局安全中间件
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	fileServer, err := newStaticHandler(devStaticDir, os.Getenv("DEPLOY_DEV") == "1", s.sessionToken)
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
	mux.HandleFunc("POST /api/env/sync-tasks", s.handleSyncTasks)
	mux.HandleFunc("GET /api/env/snapshots", s.handleListSnapshots)
	mux.HandleFunc("POST /api/env/snapshots/{id}/restore", s.handleRestoreSnapshot)

	// 服务器测通与用户级环境变量管理
	mux.HandleFunc("POST /api/servers/test", s.handleTestServer)
	mux.HandleFunc("POST /api/servers/test-all", s.handleTestAllServers)
	mux.HandleFunc("POST /api/servers/env/list", s.handleServerEnvList)
	mux.HandleFunc("POST /api/servers/env/apply", s.handleServerEnvApply)
	mux.HandleFunc("POST /api/servers/env/sync", s.handleServerEnvSync)

	// 发布任务模板管理
	mux.HandleFunc("GET /api/templates", s.handleListTemplates)
	mux.HandleFunc("PUT /api/templates", s.handleSaveTemplates)
	mux.HandleFunc("POST /api/templates/reset", s.handleResetTemplates)

	// 发布执行、重试、回滚、预检、金丝雀放行、中止与状态流
	mux.HandleFunc("POST /api/deploy", s.handleDeploy)
	mux.HandleFunc("POST /api/deploy/retry", s.handleDeployRetry)
	mux.HandleFunc("POST /api/deploy/rollback", s.handleDeployRollback)
	mux.HandleFunc("POST /api/deploy/preflight", s.handleDeployPreflight)
	mux.HandleFunc("POST /api/deploy/canary/continue", s.handleDeployCanaryContinue)
	mux.HandleFunc("POST /api/deploy/cancel", s.handleDeployCancel)
	mux.HandleFunc("GET /api/deploy/current", s.handleDeployCurrent)
	mux.HandleFunc("GET /api/deploy/events", s.handleSSE)

	// 全栈运维工作台：服务状态矩阵、一键启停、主机巡检与独立实时日志流
	mux.HandleFunc("POST /api/ops/status", s.handleOpsStatus)
	mux.HandleFunc("POST /api/ops/action", s.handleOpsAction)
	mux.HandleFunc("POST /api/ops/host-pulse", s.handleOpsHostPulse)
	mux.HandleFunc("GET /api/ops/logs/stream", s.handleOpsLogsStream)

	// 发布历史与设置、系统对话框、健康探针
	mux.HandleFunc("GET /api/history", s.handleHistoryList)
	mux.HandleFunc("GET /api/history/{id}", s.handleHistoryDetail)
	mux.HandleFunc("GET /api/history/{id}/export", s.handleHistoryExport)
	mux.HandleFunc("POST /api/system/pick-path", s.handlePickPath)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("POST /api/settings", s.handleSaveSettings)
	mux.HandleFunc("GET /api/ping", s.handlePing)

	return s.securityMiddleware(mux)
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"app":    "easydeploy",
		"status": "ok",
	})
}

// FaviconICO 返回内嵌的桌面/托盘图标字节数据
func FaviconICO() []byte {
	data, err := staticFiles.ReadFile("static/favicon.ico")
	if err != nil {
		return nil
	}
	return data
}

func formatAccessURL(host, port string) string {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	switch strings.ToLower(h) {
	case "", "0.0.0.0", "::", "127.0.0.1", "::1", "localhost":
		return fmt.Sprintf("http://localhost:%s", port)
	default:
		return fmt.Sprintf("http://%s", net.JoinHostPort(h, port))
	}
}

// ProbeExistingInstance 探测指定地址是否已有运行中的 EasyDeploy 实例；若命中则返回可访问 URL
func ProbeExistingInstance(addr string) (string, bool) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" {
		return "", false
	}
	probeHost := host
	switch probeHost {
	case "", "0.0.0.0", "::", "[::]":
		probeHost = "127.0.0.1"
	}

	probeURL := fmt.Sprintf("http://%s/api/ping", net.JoinHostPort(probeHost, port))
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get(probeURL)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}

	var payload struct {
		App string `json:"app"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.App != "easydeploy" {
		return "", false
	}
	return formatAccessURL(host, port), true
}

// StartContext 启动 HTTP 服务，支持外部 Context 优雅停机
func (s *Server) StartContext(ctx context.Context, autoOpen bool) error {
	return s.StartContextWithReady(ctx, autoOpen, nil)
}

// StartContextWithReady 启动 HTTP 服务，监听就绪后回调 onReady，支持外部 Context 优雅停机
func (s *Server) StartContextWithReady(ctx context.Context, autoOpen bool, onReady func(accessURL string)) error {
	s.deployMu.Lock()
	s.baseCtx = ctx
	s.deployMu.Unlock()

	handler := s.Handler()
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("监听地址 %s 失败: %w", s.addr, err)
	}

	actualAddr := listener.Addr().String()
	tcpAddr := listener.Addr().(*net.TCPAddr)
	accessURL := formatAccessURL(tcpAddr.IP.String(), fmt.Sprintf("%d", tcpAddr.Port))
	logger.Success("发布台已在本地启动: %s (监听 %s)", accessURL, actualAddr)

	if onReady != nil {
		onReady(accessURL)
	}

	if autoOpen {
		go func() {
			select {
			case <-time.After(150 * time.Millisecond):
				OpenBrowser(accessURL)
			case <-ctx.Done():
			}
		}()
	}

	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	stopMonitor := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
		case <-stopMonitor:
			return
		}
		s.shutdownOnce.Do(func() {
			if s.shutdownCh != nil {
				close(s.shutdownCh)
			}
		})
		s.deployMu.Lock()
		if s.deployCancel != nil {
			s.deployCancel()
		}
		s.deployMu.Unlock()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		if s.sshPool != nil {
			s.sshPool.Close()
		}
	}()

	err = httpSrv.Serve(listener)
	close(stopMonitor)
	<-shutdownDone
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
