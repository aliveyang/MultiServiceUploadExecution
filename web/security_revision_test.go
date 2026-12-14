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

func TestSecurityTokenAndOriginDefense(t *testing.T) {
	srv := NewServer("127.0.0.1:0", t.TempDir())
	h := srv.Handler()

	// 1. 首页必须注入 <meta name="ed-token">
	recHome := httptest.NewRecorder()
	h.ServeHTTP(recHome, httptest.NewRequest(http.MethodGet, "/", nil))
	if recHome.Code != http.StatusOK {
		t.Fatalf("期望首页 200，实际 %d", recHome.Code)
	}
	if !strings.Contains(recHome.Body.String(), srv.SessionToken()) {
		t.Fatalf("首页未注入 sessionToken")
	}

	// 2. 无 Origin/Referer 且无 Token 的写请求必须被 403 拦截
	reqNoOrigin := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	recNoOrigin := httptest.NewRecorder()
	h.ServeHTTP(recNoOrigin, reqNoOrigin)
	if recNoOrigin.Code != http.StatusForbidden {
		t.Fatalf("无 Origin/Referer 且无 Token 应返回 403，实际 %d", recNoOrigin.Code)
	}

	// 3. 携带错误 Token 即使有回环 Origin 也必须被 403 拦截
	reqBadTok := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	reqBadTok.Header.Set("Origin", "http://127.0.0.1:8080")
	reqBadTok.Header.Set("X-EasyDeploy-Token", "wrong-token")
	recBadTok := httptest.NewRecorder()
	h.ServeHTTP(recBadTok, reqBadTok)
	if recBadTok.Code != http.StatusForbidden {
		t.Fatalf("错误 Token 应返回 403，实际 %d", recBadTok.Code)
	}

	// 4. 无 Origin/Referer 但携带正确 Token 允许通过
	reqGoodTok := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{"maxWorkers":5}`))
	reqGoodTok.Header.Set("X-EasyDeploy-Token", srv.SessionToken())
	recGoodTok := httptest.NewRecorder()
	h.ServeHTTP(recGoodTok, reqGoodTok)
	if recGoodTok.Code != http.StatusOK {
		t.Fatalf("携带正确 Token 应返回 200，实际 %d: %s", recGoodTok.Code, recGoodTok.Body.String())
	}
}

func TestEnvSaveRevisionOptimisticLock(t *testing.T) {
	srv := NewServer("127.0.0.1:0", t.TempDir())
	h := srv.Handler()

	// 先读取初始配置
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/env", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/env 失败: %d", recGet.Code)
	}
	var cfg config.EnvConfig
	if err := json.Unmarshal(recGet.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}

	// 第一次保存应成功，Revision 递增为 1
	cfg.Meta.Name = "Tab-A 更新"
	body1, _ := json.Marshal(cfg)
	req1 := httptest.NewRequest(http.MethodPut, "/api/env", bytes.NewReader(body1))
	req1.Header.Set("X-EasyDeploy-Token", srv.SessionToken())
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("首次保存应成功，实际 %d: %s", rec1.Code, rec1.Body.String())
	}
	var saved1 config.EnvConfig
	_ = json.Unmarshal(rec1.Body.Bytes(), &saved1)
	if saved1.Revision != 1 {
		t.Fatalf("期望 Revision=1，实际 %d", saved1.Revision)
	}

	// 第二次使用最新 Revision=1 保存，Revision 递增为 2
	saved1.Meta.Name = "Tab-A 二次更新"
	body2, _ := json.Marshal(saved1)
	req2 := httptest.NewRequest(http.MethodPut, "/api/env", bytes.NewReader(body2))
	req2.Header.Set("X-EasyDeploy-Token", srv.SessionToken())
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("二次保存应成功，实际 %d", rec2.Code)
	}

	// 第三次使用过期的 Revision=1 提交，应触发 409 revision_conflict
	saved1.Meta.Name = "Tab-B 过期覆盖"
	bodyStale, _ := json.Marshal(saved1)
	reqStale := httptest.NewRequest(http.MethodPut, "/api/env", bytes.NewReader(bodyStale))
	reqStale.Header.Set("X-EasyDeploy-Token", srv.SessionToken())
	recStale := httptest.NewRecorder()
	h.ServeHTTP(recStale, reqStale)
	if recStale.Code != http.StatusConflict {
		t.Fatalf("过期 Revision 应返回 409，实际 %d: %s", recStale.Code, recStale.Body.String())
	}
	if !strings.Contains(recStale.Body.String(), "revision_conflict") {
		t.Fatalf("期望响应包含 revision_conflict: %s", recStale.Body.String())
	}
}

func TestEnvDeployLockMutualExclusion(t *testing.T) {
	wsDir := t.TempDir()
	lock1, err := config.AcquireEnvDeployLock(wsDir, "prod")
	if err != nil {
		t.Fatalf("首次获取环境锁失败: %v", err)
	}
	if _, err := config.AcquireEnvDeployLock(wsDir, "prod"); err == nil {
		lock1.Release()
		t.Fatalf("期望二次获取同环境锁失败，却成功了")
	}
	lock1.Release()

	lock2, err := config.AcquireEnvDeployLock(wsDir, "prod")
	if err != nil {
		t.Fatalf("释放后再次获取环境锁应成功，实际失败: %v", err)
	}
	lock2.Release()
}
