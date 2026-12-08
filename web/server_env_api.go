package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

type serverEnvListRequest struct {
	Server config.ServerConfig `json:"server"`
}

type serverEnvApplyRequest struct {
	Server config.ServerConfig `json:"server"`
	Set    map[string]string   `json:"set,omitempty"`
	Unset  []string            `json:"unset,omitempty"`
	Remove []string            `json:"remove,omitempty"`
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
		Set:    req.Set,
		Unset:  req.Unset,
		Remove: req.Remove,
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
