package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

type serverEnvListRequest struct {
	Server config.ServerConfig `json:"server"`
}

type serverEnvApplyRequest struct {
	Server  config.ServerConfig `json:"server"`
	Set     map[string]string   `json:"set,omitempty"`
	Unset   []string            `json:"unset,omitempty"`
	Remove  []string            `json:"remove,omitempty"`
	Replace bool                `json:"replace,omitempty"`
}

type serverEnvSyncRequest struct {
	ServerIDs []string          `json:"serverIds"`
	Mode      string            `json:"mode"`
	Set       map[string]string `json:"set,omitempty"`
	Unset     []string          `json:"unset,omitempty"`
}

type serverEnvSyncItemResult struct {
	ServerID     string `json:"serverId"`
	ServerName   string `json:"serverName"`
	Host         string `json:"host"`
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
	ManagedCount int    `json:"managedCount,omitempty"`
}

func normalizeAndValidateServerConfig(srv config.ServerConfig) (config.ServerConfig, error) {
	srv.Host = strings.TrimSpace(srv.Host)
	srv.Username = strings.TrimSpace(srv.Username)
	srv.PrivateKeyPath = strings.TrimSpace(srv.PrivateKeyPath)
	srv.Name = strings.TrimSpace(srv.Name)
	if srv.Name == "" {
		srv.Name = srv.Host
	}
	if srv.Host == "" || srv.Username == "" {
		return config.ServerConfig{}, fmt.Errorf("请先填写服务器地址和登录用户名")
	}
	if srv.Password == "" && srv.PrivateKeyPath == "" {
		return config.ServerConfig{}, fmt.Errorf("请先填写登录密码或选择私钥文件")
	}
	if srv.Port <= 0 || srv.Port > 65535 {
		srv.Port = 22
	}
	if srv.ConnectTimeout <= 0 {
		srv.ConnectTimeout = 15
	}
	return srv, nil
}

// resolveServerConfigForRequest 合并表单传入的服务器信息与磁盘已存脱敏凭据并展开 ${ENV} 占位符
func (s *Server) resolveServerConfigForRequest(r *http.Request, incoming config.ServerConfig) (config.ServerConfig, error) {
	p, _ := s.resolveEnvPath(r)
	s.configMu.RLock()
	orig, err := config.LoadRawEnvConfig(p)
	s.configMu.RUnlock()

	tmpCfg := &config.EnvConfig{Servers: []config.ServerConfig{incoming}}
	if err == nil && orig != nil {
		config.MergePreservingSecrets(orig, tmpCfg)
	} else {
		config.MergePreservingSecrets(nil, tmpCfg)
		if tmpCfg.Servers[0].Password == config.SecretMask {
			tmpCfg.Servers[0].Password = ""
		}
		if tmpCfg.Servers[0].Passphrase == config.SecretMask {
			tmpCfg.Servers[0].Passphrase = ""
		}
	}

	expanded := config.ExpandEnvVariables(tmpCfg)
	srv := expanded.Servers[0]
	if err == nil && orig != nil && strings.TrimSpace(srv.JumpServerID) != "" {
		expandedOrig := config.ExpandEnvVariables(orig)
		if expandedOrig != nil {
			srv = config.ResolveServerJumpChain(srv, expandedOrig.Servers)
		}
	}
	return normalizeAndValidateServerConfig(srv)
}

func (s *Server) fetchServerEnv(ctx context.Context, srv config.ServerConfig) (*deployer.RemoteEnvSnapshot, error) {
	if s.fetchServerEnvFn != nil {
		return s.fetchServerEnvFn(ctx, srv)
	}
	return deployer.FetchRemoteUserEnv(ctx, srv)
}

func (s *Server) applyServerEnv(ctx context.Context, srv config.ServerConfig, req deployer.RemoteEnvApplyRequest) (*deployer.RemoteEnvSnapshot, error) {
	if s.applyServerEnvFn != nil {
		return s.applyServerEnvFn(ctx, srv, req)
	}
	return deployer.ApplyRemoteUserEnv(ctx, srv, req)
}

func (s *Server) handleServerEnvList(w http.ResponseWriter, r *http.Request) {
	var req serverEnvListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	srv, err := s.resolveServerConfigForRequest(r, req.Server)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(srv.ConnectTimeout+10)*time.Second)
	defer cancel()

	snap, err := s.fetchServerEnv(ctx, srv)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"snapshot":  snap,
		"deploying": s.isDeploying.Load(),
	})
}

func (s *Server) handleServerEnvApply(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "当前已有发布任务正在执行，暂不允许修改远端环境变量")
		return
	}

	var req serverEnvApplyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	applyReq := deployer.RemoteEnvApplyRequest{
		Set:     req.Set,
		Unset:   req.Unset,
		Remove:  req.Remove,
		Replace: req.Replace,
	}
	if err := deployer.ValidateRemoteEnvApplyRequest(applyReq); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	srv, err := s.resolveServerConfigForRequest(r, req.Server)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(srv.ConnectTimeout+15)*time.Second)
	defer cancel()

	snap, err := s.applyServerEnv(ctx, srv, applyReq)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}

	logger.System("已更新服务器 %s (%s) 的远端用户环境变量（设置 %d 项，屏蔽 %d 项，移除 %d 项）",
		srv.Name, srv.Host, len(applyReq.Set), len(applyReq.Unset), len(applyReq.Remove))

	writeJSON(w, http.StatusOK, map[string]any{
		"snapshot": snap,
	})
}

func countManagedEnvItems(snap *deployer.RemoteEnvSnapshot) int {
	if snap == nil {
		return 0
	}
	cnt := 0
	for _, it := range snap.Items {
		switch it.Source {
		case deployer.EnvSourceManagedAdd, deployer.EnvSourceManagedOverride, deployer.EnvSourceManagedUnset:
			cnt++
		}
	}
	return cnt
}

func (s *Server) handleServerEnvSync(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "当前已有发布任务正在执行，暂不允许修改远端环境变量")
		return
	}

	var req serverEnvSyncRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	mode := strings.TrimSpace(strings.ToLower(req.Mode))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		writeJSONError(w, http.StatusBadRequest, "同步模式仅支持 merge 或 replace")
		return
	}

	seenID := make(map[string]bool, len(req.ServerIDs))
	targetIDs := make([]string, 0, len(req.ServerIDs))
	for _, rawID := range req.ServerIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seenID[id] {
			continue
		}
		seenID[id] = true
		targetIDs = append(targetIDs, id)
	}
	if len(targetIDs) == 0 {
		writeJSONError(w, http.StatusBadRequest, "请至少选择一台目标服务器")
		return
	}

	applyReq := deployer.RemoteEnvApplyRequest{
		Set:     req.Set,
		Unset:   req.Unset,
		Replace: mode == "replace",
	}
	if err := deployer.ValidateRemoteEnvApplyRequest(applyReq); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	p, _ := s.resolveEnvPath(r)
	s.configMu.RLock()
	orig, err := config.LoadRawEnvConfig(p)
	s.configMu.RUnlock()
	if err != nil || orig == nil {
		writeJSONError(w, http.StatusBadRequest, "读取当前环境服务器配置失败")
		return
	}
	expanded := config.ExpandEnvVariables(orig)
	srvMap := make(map[string]config.ServerConfig, len(expanded.Servers))
	for _, sc := range expanded.Servers {
		srvMap[sc.ID] = sc
	}

	results := make([]serverEnvSyncItemResult, len(targetIDs))
	sem := make(chan struct{}, s.effectiveMaxWorkers())
	var wg sync.WaitGroup

	for i, id := range targetIDs {
		rawSrv, ok := srvMap[id]
		if !ok {
			results[i] = serverEnvSyncItemResult{
				ServerID: id,
				OK:       false,
				Error:    "未在当前环境中找到该服务器",
			}
			continue
		}
		if strings.TrimSpace(rawSrv.JumpServerID) != "" {
			rawSrv = config.ResolveServerJumpChain(rawSrv, expanded.Servers)
		}
		normSrv, normErr := normalizeAndValidateServerConfig(rawSrv)
		if normErr != nil {
			results[i] = serverEnvSyncItemResult{
				ServerID:   rawSrv.ID,
				ServerName: rawSrv.Name,
				Host:       rawSrv.Host,
				OK:         false,
				Error:      normErr.Error(),
			}
			continue
		}

		wg.Add(1)
		go func(idx int, sc config.ServerConfig) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.Context().Done():
				results[idx] = serverEnvSyncItemResult{
					ServerID:   sc.ID,
					ServerName: sc.Name,
					Host:       sc.Host,
					OK:         false,
					Error:      "批量同步已取消",
				}
				return
			}

			ctx, cancel := context.WithTimeout(r.Context(), time.Duration(sc.ConnectTimeout+15)*time.Second)
			snap, applyErr := s.applyServerEnv(ctx, sc, applyReq)
			cancel()
			if applyErr != nil {
				results[idx] = serverEnvSyncItemResult{
					ServerID:   sc.ID,
					ServerName: sc.Name,
					Host:       sc.Host,
					OK:         false,
					Error:      applyErr.Error(),
				}
				return
			}
			results[idx] = serverEnvSyncItemResult{
				ServerID:     sc.ID,
				ServerName:   sc.Name,
				Host:         sc.Host,
				OK:           true,
				ManagedCount: countManagedEnvItems(snap),
			}
		}(i, normSrv)
	}
	wg.Wait()

	succeeded := 0
	for _, item := range results {
		if item.OK {
			succeeded++
		}
	}
	failed := len(results) - succeeded
	logger.System("已批量同步环境变量至 %d 台服务器（模式: %s，成功 %d 台，失败 %d 台；设置 %d 项，屏蔽 %d 项）",
		len(results), mode, succeeded, failed, len(applyReq.Set), len(applyReq.Unset))

	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      mode,
		"total":     len(results),
		"succeeded": succeeded,
		"failed":    failed,
		"results":   results,
	})
}
