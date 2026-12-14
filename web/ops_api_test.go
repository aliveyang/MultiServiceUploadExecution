package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"multi-service-deploy/config"
)

func TestOpsEndpointsProdGuardAndLogStreamAuth(t *testing.T) {
	srv := NewServer("127.0.0.1:0", t.TempDir())
	h := srv.Handler()

	// 创建 prod 环境与带 OpsProfile 的任务
	prodCfg := config.DefaultEnvConfig("prod", "生产环境", config.EnvLevelProd)
	prodCfg.Servers = []config.ServerConfig{
		{ID: "s1", Name: "生产1", Host: "10.0.0.1", Port: 22, Username: "root", AuthType: "password", Password: "pwd"},
	}
	prodCfg.Tasks = []config.TaskConfig{
		{
			ID:        "t1",
			Name:      "订单服务",
			ServerIDs: []string{"s1"},
			Ops: &config.TaskOpsConfig{
				RestartCommand: "systemctl restart order-api",
				StopCommand:    "systemctl stop order-api",
			},
		},
	}
	p, _ := config.GetEnvPath(srv.workspaceDir, "prod")
	if err := config.SaveEnvConfig(p, prodCfg); err != nil {
		t.Fatal(err)
	}

	// 1. prod 环境执行 stop/restart 未提供 prodConfirm 必须返回 400
	body, _ := json.Marshal(map[string]any{
		"taskId":   "t1",
		"serverId": "s1",
		"action":   "restart",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/ops/action?env=prod", bytes.NewReader(body))
	req.Header.Set("X-EasyDeploy-Token", srv.SessionToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("prod 环境缺少口令应返回 400，实际 %d: %s", rec.Code, rec.Body.String())
	}

	// 2. 独立 SSE 日志流无 token 无 Referer 必须返回 403
	reqNoTok := httptest.NewRequest(http.MethodGet, "/api/ops/logs/stream?env=prod&taskId=t1", nil)
	recNoTok := httptest.NewRecorder()
	h.ServeHTTP(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("日志流无 Token 应返回 403，实际 %d", recNoTok.Code)
	}

	// 3. 携带有效 token 但任务未配置日志源，应返回 400 明确提示
	reqNoSrc := httptest.NewRequest(http.MethodGet, "/api/ops/logs/stream?env=prod&taskId=t1&token="+srv.SessionToken(), nil)
	recNoSrc := httptest.NewRecorder()
	h.ServeHTTP(recNoSrc, reqNoSrc)
	if recNoSrc.Code != http.StatusBadRequest || !strings.Contains(recNoSrc.Body.String(), "日志源") {
		t.Fatalf("期望 400 未配置日志源提示，实际 %d: %s", recNoSrc.Code, recNoSrc.Body.String())
	}
}
