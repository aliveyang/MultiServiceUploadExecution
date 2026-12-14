package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	} else if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", "http://127.0.0.1:8080")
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

func TestTemplatesLifecycleAndCSRF(t *testing.T) {
	_, h := newTestServer(t)

	// 1. 默认返回 4 个内置模板
	rr := doJSONReq(t, h, http.MethodGet, "/api/templates", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/templates failed: %d %s", rr.Code, rr.Body.String())
	}
	var listResp struct {
		Templates []config.TaskTemplate `json:"templates"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Templates) != 4 {
		t.Fatalf("expected 4 default templates, got %d", len(listResp.Templates))
	}

	// 2. 跨站 Origin 修改模板必须被 CSRF 拦截
	rr = doJSONReq(t, h, http.MethodPut, "/api/templates", map[string]any{"templates": listResp.Templates}, "https://evil.example.com")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected cross-origin PUT /api/templates to return 403, got %d", rr.Code)
	}

	// 3. 修改已有模板并新增自定义模板
	updated := append([]config.TaskTemplate{}, listResp.Templates...)
	updated[0].Name = "自定义 Java 模板"
	updated = append(updated, config.TaskTemplate{
		ID:          "tpl-custom",
		Name:        "自定义 Go 服务",
		Description: "编译上传并重启",
		Category:    config.CategoryScript,
		DefaultName: "go-app",
		Steps: []config.StepConfig{
			{ID: "st1", Type: config.StepLocalCmd, Name: "编译", Command: "go build -o app ."},
			{ID: "st2", Type: config.StepUpload, Name: "上传", LocalPath: "app", RemotePath: "/opt/apps/go-app/", BackupRemote: true},
		},
	})
	rr = doJSONReq(t, h, http.MethodPut, "/api/templates", map[string]any{"templates": updated}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/templates failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = doJSONReq(t, h, http.MethodGet, "/api/templates", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/templates after update failed: %d", rr.Code)
	}
	var afterSave struct {
		Templates []config.TaskTemplate `json:"templates"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &afterSave)
	if len(afterSave.Templates) != 5 || afterSave.Templates[0].Name != "自定义 Java 模板" || afterSave.Templates[4].ID != "tpl-custom" {
		t.Fatalf("unexpected templates after save: %+v", afterSave.Templates)
	}

	// 4. 高危路径模板必须返回 400
	bad := []config.TaskTemplate{{
		ID:       "tpl-danger",
		Name:     "高危模板",
		Category: config.CategoryScript,
		Steps:    []config.StepConfig{{ID: "st1", Type: config.StepUpload, LocalPath: "dist", RemotePath: "/etc", CleanRemote: true}},
	}}
	rr = doJSONReq(t, h, http.MethodPut, "/api/templates", map[string]any{"templates": bad}, "http://localhost:8080")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected dangerous template to return 400, got %d", rr.Code)
	}

	// 5. POST /api/templates/reset 恢复内置 4 个模板
	rr = doJSONReq(t, h, http.MethodPost, "/api/templates/reset", map[string]any{}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/templates/reset failed: %d %s", rr.Code, rr.Body.String())
	}
	var resetResp struct {
		Templates []config.TaskTemplate `json:"templates"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resetResp)
	if len(resetResp.Templates) != 4 || resetResp.Templates[0].Name != "Java / Maven 服务" {
		t.Fatalf("unexpected templates after reset: %+v", resetResp.Templates)
	}
}

func TestDeployConcurrencyHistoryNoDeadlockAndSSEHeaders(t *testing.T) {
	srv, h := newTestServer(t)

	// 接通真实 OnLog 回调验证无自死锁（ARCH-14）
	prevLog := logger.GetOnLog()
	logger.SetOnLog(func(line string) { srv.hub.Broadcast(line) })
	t.Cleanup(func() { logger.SetOnLog(prevLog) })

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

func TestAuditFixes_EnvNotFoundCleanupOverrides(t *testing.T) {
	srv, h := newTestServer(t)

	// 1. GET /api/env?env=nonexistent 返回 404 且不自动创建文件
	rr := doJSONReq(t, h, http.MethodGet, "/api/env?env=nonexistent", nil, "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent env, got %d", rr.Code)
	}
	if _, err := os.Stat(filepath.Join(srv.workspaceDir, "nonexistent.json")); !os.IsNotExist(err) {
		t.Fatal("GET /api/env?env=nonexistent must not create file")
	}

	// 2. 删除环境同步清理隔离目录
	rr = doJSONReq(t, h, http.MethodPost, "/api/envs", map[string]any{"id": "temp-env", "name": "临时"}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("create temp-env failed: %d", rr.Code)
	}
	isoDir := filepath.Join(srv.workspaceDir, "temp-env", "history")
	_ = os.MkdirAll(isoDir, 0700)
	_ = os.WriteFile(filepath.Join(isoDir, "dummy"), []byte("x"), 0600)

	rr = doJSONReq(t, h, http.MethodDelete, "/api/envs/temp-env", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("delete temp-env failed: %d", rr.Code)
	}
	if _, err := os.Stat(filepath.Join(srv.workspaceDir, "temp-env")); !os.IsNotExist(err) {
		t.Fatal("expected isolated env dir to be removed on DeleteEnv")
	}

	// 3. overrides.serverIds 显式为空切片时不回退全量服务器
	emptySrvs := []string{}
	cfg := &config.EnvConfig{
		Meta:    config.EnvMeta{Name: "test"},
		Servers: []config.ServerConfig{{ID: "s1", Name: "s1", Host: "10.0.0.1", Username: "root", Password: "pwd"}},
		Tasks: []config.TaskConfig{{
			ID:        "t1",
			Name:      "task1",
			ServerIDs: []string{"s1"},
			Steps:     []config.StepConfig{{ID: "st1", Type: config.StepLocalCmd, Command: "echo ok"}},
		}},
	}
	plan, err := buildRunPlanFromRequest(cfg, "default", deployRequest{
		TaskIDs:   []string{"t1"},
		Overrides: map[string]deployOverride{"t1": {ServerIDs: &emptySrvs}},
	}, 2)
	if err != nil {
		t.Fatalf("buildRunPlanFromRequest failed: %v", err)
	}
	if len(plan.Stages[0][0].Servers) != 0 {
		t.Fatalf("expected empty serverIds override to keep 0 servers, got %d", len(plan.Stages[0][0].Servers))
	}

	// 4. POST /api/deploy/retry 非法 runId 必须直接拒绝
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy/retry", map[string]string{"runId": "../../evil"}, "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid retry runId to return 400, got %d", rr.Code)
	}

	// 5. 清空 listenAddr 当当前监听非默认地址时提示需要重启
	s2 := NewServer("127.0.0.1:18080", t.TempDir())
	rr = doJSONReq(t, s2.Handler(), http.MethodPost, "/api/settings", config.Settings{MaxWorkers: 10, ListenAddr: ""}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("saveSettings failed: %d %s", rr.Code, rr.Body.String())
	}
	var stResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &stResp)
	if restart, _ := stResp["restartRequired"].(bool); !restart {
		t.Fatalf("expected restartRequired=true when clearing non-default listenAddr, got %+v", stResp)
	}

	// 6. POST /api/system/pick-path 并发防重入返回 409
	srv.isPicking.Store(true)
	rr = doJSONReq(t, h, http.MethodPost, "/api/system/pick-path?mode=folder", map[string]any{}, "")
	srv.isPicking.Store(false)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected concurrent pick-path to return 409, got %d", rr.Code)
	}
}

func TestAuditFixes_SSEReplayAndGracefulShutdown(t *testing.T) {
	prevLog := logger.GetOnLog()
	t.Cleanup(func() { logger.SetOnLog(prevLog) })

	srv := NewServer("127.0.0.1:0", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.StartContextWithReady(ctx, false, func(accessURL string) {
			readyCh <- accessURL
		})
	}()

	accessURL := <-readyCh

	// 记录基准 seq 后广播两条日志
	srv.hub.mu.Lock()
	baseSeq := srv.hub.seq
	srv.hub.mu.Unlock()
	srv.hub.Broadcast("line-before-1")
	srv.hub.Broadcast("line-before-2")

	req, _ := http.NewRequest(http.MethodGet, accessURL+"/api/deploy/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatUint(baseSeq, 10))
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("connect SSE failed: %v", err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	var seen strings.Builder
	for i := 0; i < 40; i++ {
		line, rErr := reader.ReadString('\n')
		seen.WriteString(line)
		if strings.Contains(line, "[CONNECTED]") {
			break
		}
		if rErr != nil {
			break
		}
	}
	bodyText := seen.String()
	if !strings.Contains(bodyText, "line-before-1") || !strings.Contains(bodyText, "line-before-2") || !strings.Contains(bodyText, "[CONNECTED]") {
		t.Fatalf("expected replayed lines and [CONNECTED], got %q", bodyText)
	}

	// 取消服务 Context 时，即使有活跃 SSE 长连接也应立刻完成停机（远小于 3s）
	shutStart := time.Now()
	cancel()
	if sErr := <-errCh; sErr != nil {
		t.Fatalf("StartContextWithReady returned error: %v", sErr)
	}
	if time.Since(shutStart) > time.Second {
		t.Fatalf("expected graceful shutdown with active SSE within 1s, took %v", time.Since(shutStart))
	}
}

func TestSSEHubRingBufferOverflowReplay(t *testing.T) {
	h := newSSEHub()
	for i := 1; i <= sseHistoryLimit+100; i++ {
		h.Broadcast("msg-" + strconv.Itoa(i))
	}
	ch := make(chan sseMessage, 16)
	// 从溢出后倒数第 5 条之后订阅，应精确补发最后 5 条
	since := uint64(sseHistoryLimit + 100 - 5)
	replay, curSeq := h.subscribe(ch, since, true)
	defer h.unregister(ch)

	if curSeq != uint64(sseHistoryLimit+100) {
		t.Fatalf("expected curSeq=%d, got %d", sseHistoryLimit+100, curSeq)
	}
	if len(replay) != 5 {
		t.Fatalf("expected 5 replayed messages after overflow, got %d", len(replay))
	}
	if replay[0].data != "msg-4192" || replay[4].data != "msg-4196" {
		t.Fatalf("unexpected ring replay range: first=%q last=%q", replay[0].data, replay[4].data)
	}
}

func TestSecurityWriteLockLogTailAndHistoryPrune(t *testing.T) {
	srv, h := newTestServer(t)

	// 1. Sec-Fetch-Site: cross-site 必须拦截 403
	req := httptest.NewRequest(http.MethodPost, "/api/envs", bytes.NewBufferString(`{"id":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected Sec-Fetch-Site: cross-site to return 403, got %d", rr.Code)
	}

	// 2. 部署执行中 PUT /api/env 必须返回 409
	srv.isDeploying.Store(true)
	rr = doJSONReq(t, h, http.MethodPut, "/api/env", config.DefaultEnvConfig("default", "测试", config.EnvLevelTest), "")
	srv.isDeploying.Store(false)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected PUT /api/env during deployment to return 409, got %d", rr.Code)
	}

	// 3. 日志超过 2000 行时保留最新尾部（确保最后一行错误可见）
	col := srv.history.begin("default", "run-tail-test")
	srv.recordRunEvent(deployer.RunEvent{
		Type:    deployer.EventRunStarted,
		Payload: &deployer.RunRecord{ID: "run-tail-test", EnvID: "default", Status: deployer.StatusRunning, Start: time.Now()},
	})
	col.observe(deployer.RunEvent{
		Type:    deployer.EventRunStarted,
		Payload: &deployer.RunRecord{ID: "run-tail-test", EnvID: "default", Status: deployer.StatusRunning, Start: time.Now()},
	})
	for i := 1; i <= maxStepLogsPerNode+50; i++ {
		ev := deployer.RunEvent{
			Type: deployer.EventStepLog,
			Payload: deployer.StepLogPayload{
				NodeKey: "t1:srv1",
				StepID:  "st1",
				Text:    "line-" + strconv.Itoa(i),
			},
		}
		srv.recordRunEvent(ev)
		col.observe(ev)
	}
	srv.runMu.RLock()
	liveLogs := srv.currentLogs["t1:srv1"].Slice()
	srv.runMu.RUnlock()
	if len(liveLogs) != maxStepLogsPerNode || liveLogs[0].Text != "line-51" || liveLogs[len(liveLogs)-1].Text != "line-2050" {
		t.Fatalf("unexpected live tail logs: len=%d first=%q last=%q", len(liveLogs), liveLogs[0].Text, liveLogs[len(liveLogs)-1].Text)
	}

	// 4. 历史归档超过上限自动清理最旧批次
	dir := historyDir(srv.workspaceDir, "default")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxHistoryRecordsPerEnv+5; i++ {
		rid := "20260101-0000" + strconv.Itoa(10+i)
		_ = os.WriteFile(runFilePath(srv.workspaceDir, "default", rid, ".json"), []byte(`{}`), 0644)
		_ = os.WriteFile(runFilePath(srv.workspaceDir, "default", rid, ".logs.json"), []byte(`{}`), 0644)
	}
	pruneOldHistory(dir, maxHistoryRecordsPerEnv)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	jsonCount := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") && !strings.HasSuffix(e.Name(), ".logs.json") {
			jsonCount++
		}
	}
	if jsonCount != maxHistoryRecordsPerEnv {
		t.Fatalf("expected %d retained history records after prune, got %d", maxHistoryRecordsPerEnv, jsonCount)
	}
	if _, err := os.Stat(runFilePath(srv.workspaceDir, "default", "20260101-000010", ".json")); !os.IsNotExist(err) {
		t.Fatal("expected oldest history json to be pruned")
	}
	if _, err := os.Stat(runFilePath(srv.workspaceDir, "default", "20260101-000010", ".logs.json")); !os.IsNotExist(err) {
		t.Fatal("expected oldest history logs.json to be pruned")
	}
}

func TestServerEnvEndpointsSecurityAndFlow(t *testing.T) {
	srv, h := newTestServer(t)

	// 1. 跨站 Origin 必须被 CSRF 中间件拦截
	for _, path := range []string{"/api/servers/env/list", "/api/servers/env/apply"} {
		rr := doJSONReq(t, h, http.MethodPost, path, map[string]any{}, "https://evil.example.com")
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected cross-origin %s to return 403, got %d", path, rr.Code)
		}
	}

	// 2. 写入带占位符密码的服务器配置
	t.Setenv("TEST_SRV_ENV_PASS", "real-ssh-pass")
	cfg := config.DefaultEnvConfig("default", "测试环境", config.EnvLevelTest)
	cfg.Servers = []config.ServerConfig{
		{
			ID:       "srv-env-1",
			Name:     "测试节点",
			Host:     "10.0.0.18",
			Port:     22,
			Username: "deploy",
			AuthType: "password",
			Password: "${TEST_SRV_ENV_PASS}",
		},
	}
	if rr := doJSONReq(t, h, http.MethodPut, "/api/env", cfg, "http://127.0.0.1:8080"); rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/env failed: %d %s", rr.Code, rr.Body.String())
	}

	var fetchedSrv config.ServerConfig
	srv.fetchServerEnvFn = func(ctx context.Context, s config.ServerConfig) (*deployer.RemoteEnvSnapshot, error) {
		fetchedSrv = s
		return &deployer.RemoteEnvSnapshot{
			Home:         "/home/deploy",
			User:         "deploy",
			Shell:        "/bin/bash",
			ManagedFile:  "/home/deploy/.easydeploy_env",
			MountedFiles: []string{"/home/deploy/.profile"},
			Items: []deployer.RemoteEnvItem{
				{Key: "APP_SECRET", Value: "top-secret-val", Source: deployer.EnvSourceManagedAdd, Sensitive: true},
				{Key: "PATH", Value: "/usr/bin", Source: deployer.EnvSourceInherited, HasInherited: true, InheritedValue: "/usr/bin", Protected: true},
			},
		}, nil
	}

	var appliedReq deployer.RemoteEnvApplyRequest
	srv.applyServerEnvFn = func(ctx context.Context, s config.ServerConfig, req deployer.RemoteEnvApplyRequest) (*deployer.RemoteEnvSnapshot, error) {
		appliedReq = req
		return &deployer.RemoteEnvSnapshot{
			Home:         "/home/deploy",
			User:         "deploy",
			Shell:        "/bin/bash",
			ManagedFile:  "/home/deploy/.easydeploy_env",
			MountedFiles: []string{"/home/deploy/.profile"},
			Items: []deployer.RemoteEnvItem{
				{Key: "NEW_TOKEN", Value: req.Set["NEW_TOKEN"], Source: deployer.EnvSourceManagedAdd, Sensitive: true},
			},
		}, nil
	}

	// 3. 使用掩码 ****** 提交列表查询，应自动还原并展开 ${TEST_SRV_ENV_PASS}
	maskedSrv := config.ServerConfig{
		ID:       "srv-env-1",
		Name:     "测试节点",
		Host:     "10.0.0.18",
		Port:     22,
		Username: "deploy",
		AuthType: "password",
		Password: config.SecretMask,
	}
	rr := doJSONReq(t, h, http.MethodPost, "/api/servers/env/list", map[string]any{"server": maskedSrv}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/servers/env/list failed: %d %s", rr.Code, rr.Body.String())
	}
	if fetchedSrv.Password != "real-ssh-pass" {
		t.Fatalf("expected expanded password passed to fetcher, got %q", fetchedSrv.Password)
	}

	// 4. 部署执行中：list 必须放行且返回 deploying=true，apply 必须返回 409
	srv.isDeploying.Store(true)
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/list", map[string]any{"server": maskedSrv}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"deploying":true`) {
		t.Fatalf("expected list during deploy to succeed with deploying=true, got %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/apply", map[string]any{
		"server": maskedSrv,
		"set":    map[string]string{"FOO": "bar"},
	}, "http://127.0.0.1:8080")
	srv.isDeploying.Store(false)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected apply during deploy to return 409, got %d", rr.Code)
	}

	// 5. 非法键名、含换行值、受保护键 unset 必须返回 400
	badPayloads := []map[string]any{
		{"server": maskedSrv, "set": map[string]string{"1BAD": "x"}},
		{"server": maskedSrv, "set": map[string]string{"GOOD": "line1\nline2"}},
		{"server": maskedSrv, "unset": []string{"PATH"}},
		{"server": maskedSrv, "unset": []string{"HOME"}},
	}
	for _, p := range badPayloads {
		rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/apply", p, "http://127.0.0.1:8080")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected invalid apply payload %+v to return 400, got %d: %s", p, rr.Code, rr.Body.String())
		}
	}

	// 6. 合法 apply 必须成功且日志绝不打印变量明文值
	var logBuf bytes.Buffer
	prevLog := logger.GetOnLog()
	logger.SetOnLog(func(line string) { logBuf.WriteString(line + "\n") })
	defer logger.SetOnLog(prevLog)

	secretVal := "super-sensitive-token-value-9988"
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/apply", map[string]any{
		"server": maskedSrv,
		"set":    map[string]string{"NEW_TOKEN": secretVal},
	}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected valid apply to return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if appliedReq.Set["NEW_TOKEN"] != secretVal {
		t.Fatalf("expected applied value %q, got %q", secretVal, appliedReq.Set["NEW_TOKEN"])
	}
	if strings.Contains(logBuf.String(), secretVal) {
		t.Fatalf("logger leaked environment variable value: %s", logBuf.String())
	}

	// 7. 磁盘无匹配服务器时传入掩码 ****** 不得放行字面量 ******
	unknownMaskedSrv := config.ServerConfig{
		ID:       "srv-nonexistent",
		Host:     "10.0.0.99",
		Port:     22,
		Username: "deploy",
		AuthType: "password",
		Password: config.SecretMask,
	}
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/list", map[string]any{"server": unknownMaskedSrv}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected unmatched masked server to return 400, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestServerEnvSyncEndpoint(t *testing.T) {
	srv, h := newTestServer(t)

	// 1. 跨站 Origin 必须被 CSRF 中间件拦截
	rr := doJSONReq(t, h, http.MethodPost, "/api/servers/env/sync", map[string]any{}, "https://evil.example.com")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected cross-origin /api/servers/env/sync to return 403, got %d", rr.Code)
	}

	// 2. 写入两台有效服务器与一台缺少凭据的服务器
	t.Setenv("TEST_SYNC_PASS_1", "sync-pass-1")
	t.Setenv("TEST_SYNC_PASS_2", "sync-pass-2")
	cfg := config.DefaultEnvConfig("default", "测试环境", config.EnvLevelTest)
	cfg.Servers = []config.ServerConfig{
		{
			ID: "srv-1", Name: "节点-1", Host: "10.0.1.1", Port: 22, Username: "deploy",
			AuthType: "password", Password: "${TEST_SYNC_PASS_1}",
		},
		{
			ID: "srv-2", Name: "节点-2", Host: "10.0.1.2", Port: 22, Username: "deploy",
			AuthType: "password", Password: "${TEST_SYNC_PASS_2}",
		},
		{
			ID: "srv-noauth", Name: "未配凭据节点", Host: "10.0.1.3", Port: 22, Username: "deploy",
			AuthType: "password",
		},
	}
	if rr := doJSONReq(t, h, http.MethodPut, "/api/env", cfg, "http://127.0.0.1:8080"); rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/env failed: %d %s", rr.Code, rr.Body.String())
	}

	var mu sync.Mutex
	calls := make(map[string]struct {
		pass string
		req  deployer.RemoteEnvApplyRequest
	})
	srv.applyServerEnvFn = func(ctx context.Context, s config.ServerConfig, req deployer.RemoteEnvApplyRequest) (*deployer.RemoteEnvSnapshot, error) {
		mu.Lock()
		calls[s.ID] = struct {
			pass string
			req  deployer.RemoteEnvApplyRequest
		}{pass: s.Password, req: req}
		mu.Unlock()
		if s.ID == "srv-2" && !req.Replace {
			return nil, fmt.Errorf("simulated ssh timeout")
		}
		items := make([]deployer.RemoteEnvItem, 0, len(req.Set)+len(req.Unset))
		for k, v := range req.Set {
			items = append(items, deployer.RemoteEnvItem{Key: k, Value: v, Source: deployer.EnvSourceManagedAdd})
		}
		for _, k := range req.Unset {
			items = append(items, deployer.RemoteEnvItem{Key: k, Source: deployer.EnvSourceManagedUnset})
		}
		return &deployer.RemoteEnvSnapshot{Items: items}, nil
	}

	// 3. 部署执行中必须返回 409
	srv.isDeploying.Store(true)
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/sync", map[string]any{
		"serverIds": []string{"srv-1"},
		"mode":      "merge",
		"set":       map[string]string{"FOO": "bar"},
	}, "http://127.0.0.1:8080")
	srv.isDeploying.Store(false)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected sync during deploy to return 409, got %d", rr.Code)
	}

	// 4. 参数校验（非法 mode、空目标列表、merge 模式空变更）
	for _, bad := range []map[string]any{
		{"serverIds": []string{"srv-1"}, "mode": "invalid", "set": map[string]string{"A": "1"}},
		{"serverIds": []string{}, "mode": "merge", "set": map[string]string{"A": "1"}},
		{"serverIds": []string{"srv-1"}, "mode": "merge"},
	} {
		rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/sync", bad, "http://127.0.0.1:8080")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected invalid sync payload %+v to return 400, got %d: %s", bad, rr.Code, rr.Body.String())
		}
	}

	// 5. merge 模式并发同步：覆盖正常成功、SSH失败、无凭据与未知 ID
	var logBuf bytes.Buffer
	prevLog := logger.GetOnLog()
	logger.SetOnLog(func(line string) { logBuf.WriteString(line + "\n") })
	defer logger.SetOnLog(prevLog)

	secretVal := "sync-secret-9981"
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/sync", map[string]any{
		"serverIds": []string{"srv-1", "srv-2", "srv-noauth", "srv-missing", "srv-1"},
		"mode":      "merge",
		"set":       map[string]string{"API_TOKEN": secretVal, "APP_ENV": "staging"},
		"unset":     []string{"OLD_PROXY"},
	}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected merge sync to return 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Mode      string `json:"mode"`
		Total     int    `json:"total"`
		Succeeded int    `json:"succeeded"`
		Failed    int    `json:"failed"`
		Results   []struct {
			ServerID     string `json:"serverId"`
			OK           bool   `json:"ok"`
			Error        string `json:"error"`
			ManagedCount int    `json:"managedCount"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode sync response failed: %v", err)
	}
	if resp.Mode != "merge" || resp.Total != 4 || resp.Succeeded != 1 || resp.Failed != 3 || len(resp.Results) != 4 {
		t.Fatalf("unexpected merge sync summary: %+v", resp)
	}
	if !resp.Results[0].OK || resp.Results[0].ServerID != "srv-1" || resp.Results[0].ManagedCount != 3 {
		t.Fatalf("unexpected srv-1 result: %+v", resp.Results[0])
	}
	if resp.Results[1].OK || !strings.Contains(resp.Results[1].Error, "simulated ssh timeout") {
		t.Fatalf("unexpected srv-2 result: %+v", resp.Results[1])
	}
	if resp.Results[2].OK || resp.Results[3].OK {
		t.Fatalf("expected srv-noauth and srv-missing to fail: %+v", resp.Results)
	}
	if calls["srv-1"].pass != "sync-pass-1" || calls["srv-1"].req.Replace {
		t.Fatalf("unexpected srv-1 call args: %+v", calls["srv-1"])
	}
	if strings.Contains(logBuf.String(), secretVal) {
		t.Fatalf("logger leaked synced secret value: %s", logBuf.String())
	}

	// 6. replace 模式允许空配置清空远端托管环境变量，且 Replace=true
	calls = make(map[string]struct {
		pass string
		req  deployer.RemoteEnvApplyRequest
	})
	rr = doJSONReq(t, h, http.MethodPost, "/api/servers/env/sync", map[string]any{
		"serverIds": []string{"srv-1", "srv-2"},
		"mode":      "replace",
	}, "http://127.0.0.1:8080")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected empty replace sync to return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode replace response failed: %v", err)
	}
	if resp.Mode != "replace" || resp.Succeeded != 2 || resp.Failed != 0 {
		t.Fatalf("unexpected replace sync summary: %+v", resp)
	}
	if !calls["srv-1"].req.Replace || !calls["srv-2"].req.Replace {
		t.Fatalf("expected Replace=true for replace mode, got %+v", calls)
	}
}

func TestV24NewEndpoints_ProdGuardPreflightSyncMergeAndHistoryExport(t *testing.T) {
	srv, h := newTestServer(t)

	// 1. 创建 prod 环境并验证无确认标识时禁止发布，传入正确 prodConfirm 后放行
	rr := doJSONReq(t, h, http.MethodPost, "/api/envs", map[string]any{"id": "prod", "name": "生产环境", "level": "prod"}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("create prod failed: %d %s", rr.Code, rr.Body.String())
	}
	prodCfg := config.DefaultEnvConfig("prod", "生产环境", config.EnvLevelProd)
	prodCfg.Variables = map[string]string{"HELLO": "world"}
	prodCfg.Tasks = []config.TaskConfig{{
		ID: "t-echo", Name: "echo-task", Category: config.CategoryScript, Tags: []string{"core"},
		Steps: []config.StepConfig{{ID: "s1", Type: config.StepLocalCmd, Name: "打印", Command: "echo ${HELLO}-${ENV_ID}"}},
	}}
	if rr := doJSONReq(t, h, http.MethodPut, "/api/env?env=prod", prodCfg, ""); rr.Code != http.StatusOK {
		t.Fatalf("save prod env failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy", map[string]any{"env": "prod", "taskIds": []string{"t-echo"}}, "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected prod deploy without prodConfirm to return 400, got %d", rr.Code)
	}

	// 2. 预检端点无需 prodConfirm 即可返回预览
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy/preflight", map[string]any{"env": "prod", "taskIds": []string{"t-echo"}}, "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "echo world-prod") {
		t.Fatalf("expected preflight preview with rendered variable, got %d %s", rr.Code, rr.Body.String())
	}

	// 3. 带 prodConfirm 与发布备注真实执行，随后验证历史搜索与 .log 导出
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy", map[string]any{
		"env": "prod", "taskIds": []string{"t-echo"}, "prodConfirm": "prod", "note": "v2.4-release",
	}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("prod deploy with confirm failed: %d %s", rr.Code, rr.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && srv.isDeploying.Load() {
		time.Sleep(20 * time.Millisecond)
	}

	rr = doJSONReq(t, h, http.MethodGet, "/api/history?env=prod&status=success&q=v2.4-release", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("history filter failed: %d", rr.Code)
	}
	var histResp struct {
		History []runSummary `json:"history"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &histResp)
	if len(histResp.History) != 1 || histResp.History[0].Note != "v2.4-release" {
		t.Fatalf("unexpected filtered history: %+v", histResp.History)
	}

	rr = doJSONReq(t, h, http.MethodGet, "/api/history/"+histResp.History[0].ID+"/export?env=prod", nil, "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "v2.4-release") || !strings.Contains(rr.Body.String(), "world-prod") {
		t.Fatalf("history export failed: code=%d body=%s", rr.Code, rr.Body.String())
	}

	// 4. 跨环境同步任务到 default，验证目标原有服务器绑定保留、任务同步成功
	rr = doJSONReq(t, h, http.MethodPost, "/api/env/sync-tasks?env=prod", map[string]any{
		"targetEnv": "default", "taskIds": []string{"t-echo"},
	}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("sync-tasks failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSONReq(t, h, http.MethodGet, "/api/env?env=default", nil, "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "t-echo") {
		t.Fatalf("expected t-echo synced to default env: %s", rr.Body.String())
	}
	var syncedDef config.EnvConfig
	_ = json.Unmarshal(rr.Body.Bytes(), &syncedDef)

	// 5. 合并导入保留已有服务器与本地目录
	defCfg := config.DefaultEnvConfig("default", "默认", config.EnvLevelTest)
	defCfg.Revision = syncedDef.Revision
	defCfg.Servers = []config.ServerConfig{{ID: "keep-s1", Name: "保留机", Host: "10.0.0.1", Username: "root", Password: "p"}}
	defCfg.Tasks = []config.TaskConfig{{ID: "t-echo", Name: "old", WorkDir: `D:\local-keep`, ServerIDs: []string{"keep-s1"}}}
	rr = doJSONReq(t, h, http.MethodPut, "/api/env?env=default", defCfg, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT default env failed: %d %s", rr.Code, rr.Body.String())
	}

	impCfg := config.DefaultEnvConfig("default", "外部", config.EnvLevelTest)
	impCfg.Tasks = []config.TaskConfig{{
		ID: "t-echo", Name: "updated-name", WorkDir: `/other/dir`,
		Steps: []config.StepConfig{{ID: "ns1", Type: config.StepLocalCmd, Command: "echo merged"}},
	}}
	rr = doJSONReq(t, h, http.MethodPost, "/api/env/import?env=default&mode=merge", impCfg, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("merge import failed: %d %s", rr.Code, rr.Body.String())
	}
	var mergedOut config.EnvConfig
	_ = json.Unmarshal(rr.Body.Bytes(), &mergedOut)
	if len(mergedOut.Servers) != 1 || mergedOut.Servers[0].ID != "keep-s1" {
		t.Fatalf("merge import should preserve existing servers: %+v", mergedOut.Servers)
	}
	if mergedOut.Tasks[0].Name != "updated-name" || mergedOut.Tasks[0].WorkDir != `D:\local-keep` || len(mergedOut.Tasks[0].ServerIDs) != 1 {
		t.Fatalf("merge import did not preserve local workDir/serverIds or update task: %+v", mergedOut.Tasks[0])
	}

	// 6. 指定不存在的 runId 重试或回滚必须返回 404，不得静默回退 currentRun
	srv.runMu.Lock()
	srv.currentRun = &deployer.RunRecord{ID: "run-existing", EnvID: "prod", Status: deployer.StatusFailed}
	srv.runMu.Unlock()

	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy/retry", map[string]any{"env": "prod", "runId": "run-not-found"}, "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected missing runId retry to return 404, got %d: %s", rr.Code, rr.Body.String())
	}
	rr = doJSONReq(t, h, http.MethodPost, "/api/deploy/rollback", map[string]any{"env": "prod", "runId": "run-not-found"}, "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected missing runId rollback to return 404, got %d: %s", rr.Code, rr.Body.String())
	}
}
