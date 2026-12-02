package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

func newTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	wsDir := t.TempDir()
	srv := NewServer("127.0.0.1:0", wsDir)
	return srv, srv.Handler()
}

func doJSONReq(t *testing.T, h http.Handler, method, target string, body any, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestGlobalCSRFMiddleware(t *testing.T) {
	_, h := newTestServer(t)

	// 恶意第三方 Origin 必须拦截
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/envs"},
		{http.MethodPut, "/api/env"},
		{http.MethodPost, "/api/deploy"},
		{http.MethodPost, "/api/settings"},
		{http.MethodDelete, "/api/envs/default"},
	} {
		rr := doJSONReq(t, h, tc.method, tc.path, map[string]any{}, "https://evil.example.com")
		if rr.Code != http.StatusForbidden {
			t.Errorf("%s %s with cross-origin expected 403, got %d", tc.method, tc.path, rr.Code)
		}
	}

	// 合法本地回环 Origin 放行
	rr := doJSONReq(t, h, http.MethodPost, "/api/envs", map[string]any{
		"id": "staging", "name": "预发环境", "level": "test",
	}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected loopback origin to succeed, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestEnvLifecycleMaskExportImport(t *testing.T) {
	srv, h := newTestServer(t)

	// 写入带密码的服务器配置
	cfg := config.DefaultEnvConfig("default", "测试环境", config.EnvLevelTest)
	cfg.Servers = []config.ServerConfig{
		{ID: "srv-1", Name: "内网机1", Host: "10.0.0.8", Port: 22, Username: "app", AuthType: "password", Password: "super-secret-password"},
	}
	rr := doJSONReq(t, h, http.MethodPut, "/api/env", cfg, "http://localhost:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/env failed: %d %s", rr.Code, rr.Body.String())
	}

	// GET /api/env 必须脱敏返回
	rr = doJSONReq(t, h, http.MethodGet, "/api/env", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/env failed: %d", rr.Code)
	}
	var masked config.EnvConfig
	if err := json.Unmarshal(rr.Body.Bytes(), &masked); err != nil {
		t.Fatal(err)
	}
	if masked.Servers[0].Password != config.SecretMask {
		t.Fatalf("expected masked password %q, got %q", config.SecretMask, masked.Servers[0].Password)
	}

	// 修改备注并以掩码回传保存，原密码必须保留
	masked.Servers[0].Note = "重要节点"
	rr = doJSONReq(t, h, http.MethodPut, "/api/env", &masked, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/env preserve failed: %d %s", rr.Code, rr.Body.String())
	}
	p, _ := config.GetEnvPath(srv.workspaceDir, "default")
	raw, _ := config.LoadRawEnvConfig(p)
	if raw.Servers[0].Password != "super-secret-password" {
		t.Fatalf("expected raw password preserved, got %q", raw.Servers[0].Password)
	}

	// 导出必须彻底清空密码
	rr = doJSONReq(t, h, http.MethodGet, "/api/env/export", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("export failed: %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "super-secret-password") {
		t.Fatal("exported config leaked real password")
	}

	// 克隆到 prod 环境并清空服务器，再切换验证 ActiveEnv 持久化
	rr = doJSONReq(t, h, http.MethodPost, "/api/envs", map[string]any{
		"id": "prod", "name": "生产环境", "level": "prod", "cloneFrom": "default", "clearServers": true,
	}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("create prod failed: %d %s", rr.Code, rr.Body.String())
	}
	st, _ := config.LoadSettings(srv.workspaceDir)
	if st.ActiveEnv != "prod" {
		t.Fatalf("expected ActiveEnv=prod, got %q", st.ActiveEnv)
	}

	// 尝试删除 prod 后仅剩 default，再删 default 应拒绝
	rr = doJSONReq(t, h, http.MethodDelete, "/api/envs/prod", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("delete prod failed: %d", rr.Code)
	}
	rr = doJSONReq(t, h, http.MethodDelete, "/api/envs/default", nil, "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected deleting last env to return 400, got %d", rr.Code)
	}
}

func TestProjectDetectSingleAndMulti(t *testing.T) {
	_, h := newTestServer(t)

	root := t.TempDir()
	javaDir := filepath.Join(root, "ifrs9-app")
	webDir := filepath.Join(root, "ifrs9v4-web")
	_ = os.MkdirAll(javaDir, 0755)
	_ = os.MkdirAll(webDir, 0755)
	_ = os.WriteFile(filepath.Join(javaDir, "pom.xml"), []byte("<project/>"), 0644)
	_ = os.WriteFile(filepath.Join(webDir, "package.json"), []byte("{}"), 0644)
	// 放置 .env 确认仅作为目录存在测试，接口绝不会读取其内容
	_ = os.WriteFile(filepath.Join(javaDir, ".env"), []byte("SECRET_KEY=DO_NOT_READ"), 0644)

	rr := doJSONReq(t, h, http.MethodPost, "/api/project/detect", map[string]string{"path": root}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("detect multi failed: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "DO_NOT_READ") {
		t.Fatal("detect endpoint must never read .env content")
	}

	var resp struct {
		Projects []detectedProject `json:"projects"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Projects) != 2 {
		t.Fatalf("expected 2 detected projects, got %d: %+v", len(resp.Projects), resp.Projects)
	}
	if resp.Projects[0].Category != config.CategoryJava || resp.Projects[1].Category != config.CategoryWeb {
		t.Fatalf("unexpected categories: %+v", resp.Projects)
	}

	// 单项目扫描
	rr = doJSONReq(t, h, http.MethodPost, "/api/project/detect", map[string]string{"path": javaDir}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("detect single failed: %d", rr.Code)
	}
	var single struct {
		Projects []detectedProject `json:"projects"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &single)
	if len(single.Projects) != 1 || single.Projects[0].Marker != "pom.xml" {
		t.Fatalf("unexpected single detect result: %+v", single.Projects)
	}
}

func TestKeysImportSecurity(t *testing.T) {
	srv, h := newTestServer(t)

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})

	rr := doJSONReq(t, h, http.MethodPost, "/api/keys", map[string]string{
		"name":    "id_rsa_test",
		"content": string(pemBytes),
	}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("import key failed: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "PRIVATE KEY") {
		t.Fatal("key API must never return private key content")
	}

	// 非法路径穿越密钥名必须拒绝
	rr = doJSONReq(t, h, http.MethodPost, "/api/keys", map[string]string{
		"name":    "../../evil",
		"content": string(pemBytes),
	}, "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected traversal key name to return 400, got %d", rr.Code)
	}

	// 检查权限（POSIX 下应为 0600，Windows 下验证文件存在）
	keyPath := filepath.Join(keysDir(srv.workspaceDir, "default"), "id_rsa_test")
	fi, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("key file not written: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 key permission, got %o", fi.Mode().Perm())
	}

	// 删除密钥
	rr = doJSONReq(t, h, http.MethodDelete, "/api/keys?id=id_rsa_test", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("delete key failed: %d", rr.Code)
	}
}

func TestDeployConcurrencyHistoryNoDeadlockAndSSEHeaders(t *testing.T) {
	srv, h := newTestServer(t)

	// 接通真实 OnLog 回调验证无自死锁（ARCH-14）
	prevLog := logger.OnLog
	logger.OnLog = func(line string) { hub.Broadcast(line) }
	t.Cleanup(func() { logger.OnLog = prevLog })

	// 配置一个仅含本机步骤的快速任务
	cfg := config.DefaultEnvConfig("default", "测试环境", config.EnvLevelTest)
	cfg.Tasks = []config.TaskConfig{
		{
			ID:       "t-local",
			Name:     "local-echo",
			Category: config.CategoryScript,
			Steps: []config.StepConfig{
				{ID: "st1", Type: config.StepLocalCmd, Name: "打印", Command: "echo deploy-ok"},
			},
		},
	}
	rr := doJSONReq(t, h, http.MethodPut, "/api/env", cfg, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("save env failed: %d %s", rr.Code, rr.Body.String())
	}

	// 校验 409 防重入锁
	srv.isDeploying.Store(true)
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy", map[string]any{"taskIds": []string{"t-local"}}, "")
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deploying, got %d", rr.Code)
	}
	rr = doJSONReq(t, h, http.MethodPost, "/api/settings", config.Settings{MaxWorkers: 5}, "")
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected settings 409 when deploying, got %d", rr.Code)
	}
	srv.isDeploying.Store(false)

	// 真实触发一次部署
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy", map[string]any{"taskIds": []string{"t-local"}}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/deploy failed: %d %s", rr.Code, rr.Body.String())
	}

	// 等待执行完成并释放锁
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !srv.isDeploying.Load() {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if srv.isDeploying.Load() {
		t.Fatal("deployment lock was not released (possible deadlock)")
	}

	// 查询历史列表与详情
	rr = doJSONReq(t, h, http.MethodGet, "/api/history", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/history failed: %d", rr.Code)
	}
	var histResp struct {
		History []runSummary `json:"history"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &histResp); err != nil {
		t.Fatal(err)
	}
	if len(histResp.History) == 0 || histResp.History[0].Status != deployer.StatusSuccess {
		t.Fatalf("expected archived successful run, got %+v", histResp.History)
	}

	runID := histResp.History[0].ID
	rr = doJSONReq(t, h, http.MethodGet, "/api/history/"+runID, nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/history/%s failed: %d", runID, rr.Code)
	}

	// 验证 SSE 响应头不开放 CORS
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/deploy/events", nil).WithContext(ctx)
	sseRR := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(sseRR, req)
		close(done)
	}()
	time.Sleep(40 * time.Millisecond)
	cancel()
	<-done
	if sseRR.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("SSE must not set Access-Control-Allow-Origin header")
	}
	if !strings.Contains(sseRR.Body.String(), "[CONNECTED]") {
		t.Fatalf("expected SSE connected line, got %q", sseRR.Body.String())
	}
}

func TestPingFaviconAndProbeExistingInstance(t *testing.T) {
	_, h := newTestServer(t)

	rr := doJSONReq(t, h, http.MethodGet, "/api/ping", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/ping failed: %d", rr.Code)
	}
	var pingResp map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &pingResp); err != nil {
		t.Fatalf("decode /api/ping failed: %v", err)
	}
	if pingResp["app"] != "easydeploy" || pingResp["status"] != "ok" {
		t.Fatalf("unexpected /api/ping payload: %+v", pingResp)
	}

	if ico := FaviconICO(); len(ico) == 0 {
		t.Fatal("FaviconICO() returned empty bytes")
	}

	ts := httptest.NewServer(h)
	addr := ts.Listener.Addr().String()
	url, ok := ProbeExistingInstance(addr)
	if !ok || !strings.HasPrefix(url, "http://localhost:") {
		t.Fatalf("expected ProbeExistingInstance(%s) to succeed, got ok=%v url=%q", addr, ok, url)
	}
	ts.Close()

	if _, ok := ProbeExistingInstance(addr); ok {
		t.Fatalf("expected ProbeExistingInstance(%s) to fail after server closed", addr)
	}
	if _, ok := ProbeExistingInstance("invalid-addr"); ok {
		t.Fatal("expected invalid address probe to return false")
	}
}
