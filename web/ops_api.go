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

type opsStatusRequest struct {
	TaskIDs []string `json:"taskIds,omitempty"`
}

// handleOpsStatus 并发探测环境内所有（或指定）任务×目标机的服务运行态矩阵
func (s *Server) handleOpsStatus(w http.ResponseWriter, r *http.Request) {
	var req opsStatusRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	envPath, envID := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	taskFilter := make(map[string]bool, len(req.TaskIDs))
	for _, id := range req.TaskIDs {
		if tid := strings.TrimSpace(id); tid != "" {
			taskFilter[tid] = true
		}
	}

	type probeJob struct {
		task   config.TaskConfig
		server config.ServerConfig
		order  int
	}
	var jobs []probeJob
	for _, t := range cfg.Tasks {
		if len(taskFilter) > 0 && !taskFilter[t.ID] {
			continue
		}
		for _, sid := range t.ServerIDs {
			srv := cfg.FindServer(sid)
			if srv == nil {
				continue
			}
			jobs = append(jobs, probeJob{task: t, server: *srv, order: len(jobs)})
		}
	}

	results := make([]deployer.ServiceStatusResult, len(jobs))
	if len(jobs) > 0 {
		redactor := config.NewSecretRedactor(config.CollectSecretValues(cfg))
		sem := make(chan struct{}, s.effectiveMaxWorkers())
		var wg sync.WaitGroup
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()

		for _, job := range jobs {
			wg.Add(1)
			go func(j probeJob) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				res := deployer.CheckServiceStatus(ctx, s.sshPool, j.server, j.task, envID, cfg.Meta.Name, cfg.Meta.Level, cfg.Variables)
				if res.Detail != "" {
					res.Detail = redactor.Redact(res.Detail)
				}
				results[j.order] = res
			}(job)
		}
		wg.Wait()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"envId":   envID,
		"results": results,
	})
}

type opsActionRequest struct {
	TaskID      string `json:"taskId"`
	ServerID    string `json:"serverId"`
	Action      string `json:"action"` // start | stop | restart
	ProdConfirm string `json:"prodConfirm,omitempty"`
}

// handleOpsAction 对指定服务×节点执行一键启动/停止/重启（prod 环境停止与重启强制校验环境确认口令）
func (s *Server) handleOpsAction(w http.ResponseWriter, r *http.Request) {
	var req opsActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "start" && action != "stop" && action != "restart" {
		writeJSONError(w, http.StatusBadRequest, "不支持的操作类型（可选: start | stop | restart）")
		return
	}

	envPath, envID := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// prod 护栏：停止与重启必须二次确认环境标识
	if cfg.Meta.Level == config.EnvLevelProd && (action == "stop" || action == "restart") {
		if err := verifyProdConfirm(cfg, envID, req.ProdConfirm); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	task := cfg.FindTask(strings.TrimSpace(req.TaskID))
	if task == nil {
		writeJSONError(w, http.StatusNotFound, "未找到目标任务")
		return
	}
	srv := cfg.FindServer(strings.TrimSpace(req.ServerID))
	if srv == nil {
		writeJSONError(w, http.StatusNotFound, "未找到目标服务器")
		return
	}

	redactor := config.NewSecretRedactor(config.CollectSecretValues(cfg))
	res := deployer.RunServiceAction(r.Context(), s.sshPool, *srv, *task, action, envID, cfg.Meta.Name, cfg.Meta.Level, cfg.Variables, redactor)
	if res.OK {
		logger.System("运维操作完成：[%s @ %s] %s (%dms)", task.Name, srv.Name, action, res.DurationMs)
	} else {
		logger.Error("运维操作失败：[%s @ %s] %s -> %s", task.Name, srv.Name, action, res.Error)
	}
	writeJSON(w, http.StatusOK, res)
}

type opsHostPulseRequest struct {
	ServerIDs []string `json:"serverIds,omitempty"`
}

// handleOpsHostPulse 并发采集主机资源与监听端口巡检快照
func (s *Server) handleOpsHostPulse(w http.ResponseWriter, r *http.Request) {
	var req opsHostPulseRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	envPath, envID := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	filter := make(map[string]bool, len(req.ServerIDs))
	for _, id := range req.ServerIDs {
		if sid := strings.TrimSpace(id); sid != "" {
			filter[sid] = true
		}
	}

	var targets []config.ServerConfig
	for _, sv := range cfg.Servers {
		if len(filter) == 0 || filter[sv.ID] {
			targets = append(targets, sv)
		}
	}

	results := make([]deployer.HostPulseResult, len(targets))
	if len(targets) > 0 {
		sem := make(chan struct{}, s.effectiveMaxWorkers())
		var wg sync.WaitGroup
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()

		for i, sv := range targets {
			wg.Add(1)
			go func(idx int, server config.ServerConfig) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				results[idx] = deployer.InspectHostPulse(ctx, s.sshPool, server)
			}(i, sv)
		}
		wg.Wait()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"envId":   envID,
		"results": results,
	})
}

// handleOpsLogsStream 独立按需 SSE 实时日志流（支持单机与多机聚合，客户端断开即刻终止远端日志进程，零僵尸进程、零全局缓冲污染）
func (s *Server) handleOpsLogsStream(w http.ResponseWriter, r *http.Request) {
	// 鉴权：独立 SSE 流校验 query token 或有效回环 Referer
	qTok := strings.TrimSpace(r.URL.Query().Get("token"))
	if qTok != "" {
		if !s.verifySessionToken(qTok) {
			http.Error(w, "Forbidden: Invalid session token", http.StatusForbidden)
			return
		}
	} else if !checkLocalOrigin(r) || strings.TrimSpace(r.Header.Get("Referer")) == "" || !isSameLoopbackPort(r) {
		http.Error(w, "Forbidden: Missing session token", http.StatusForbidden)
		return
	}

	envPath, envID := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	taskID := strings.TrimSpace(r.URL.Query().Get("taskId"))
	sourceID := strings.TrimSpace(r.URL.Query().Get("sourceId"))
	serverIDsRaw := strings.TrimSpace(r.URL.Query().Get("serverIds"))

	task := cfg.FindTask(taskID)
	if task == nil {
		writeJSONError(w, http.StatusNotFound, "未找到目标任务")
		return
	}
	if task.Ops == nil || len(task.Ops.LogSources) == 0 {
		writeJSONError(w, http.StatusBadRequest, "该任务尚未配置实时日志源（请在任务编辑抽屉的「运维画像」中添加）")
		return
	}

	var src config.LogSourceConfig
	foundSrc := false
	for _, ls := range task.Ops.LogSources {
		if sourceID == "" || ls.ID == sourceID {
			src = ls
			foundSrc = true
			break
		}
	}
	if !foundSrc {
		writeJSONError(w, http.StatusNotFound, "未找到指定的日志源")
		return
	}

	// 解析目标服务器列表（默认取任务全部绑定节点，最多同时聚合 8 台防连接风暴）
	var serverIDs []string
	if serverIDsRaw != "" {
		for _, part := range strings.Split(serverIDsRaw, ",") {
			if id := strings.TrimSpace(part); id != "" {
				serverIDs = append(serverIDs, id)
			}
		}
	} else {
		serverIDs = append(serverIDs, task.ServerIDs...)
	}
	var targets []config.ServerConfig
	for _, sid := range serverIDs {
		if sv := cfg.FindServer(sid); sv != nil {
			targets = append(targets, *sv)
			if len(targets) >= 8 {
				break
			}
		}
	}
	if len(targets) == 0 {
		writeJSONError(w, http.StatusBadRequest, "未匹配到可用的目标服务器")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	var writeMu sync.Mutex
	sendEvent := func(eventName string, payload any) {
		data, mErr := json.Marshal(payload)
		if mErr != nil {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, string(data))
		flusher.Flush()
	}

	sendEvent("stream_ready", map[string]any{
		"envId":   envID,
		"taskId":  task.ID,
		"source":  src,
		"servers": len(targets),
	})

	redactor := config.NewSecretRedactor(config.CollectSecretValues(cfg))
	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// 心跳防代理断连（受 heartbeatDone 同步，确保 handler 返回前彻底退出）
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				_, _ = fmt.Fprint(w, ": heartbeat\n\n")
				flusher.Flush()
				writeMu.Unlock()
			}
		}
	}()

	var wg sync.WaitGroup
	for _, sv := range targets {
		wg.Add(1)
		go func(server config.ServerConfig) {
			defer wg.Done()
			vars := config.BuildStepVars(envID, cfg.Meta.Name, cfg.Meta.Level, cfg.Variables, *task, &server, "ops")
			renderedSrc := src
			renderedSrc.Target = config.RenderTemplate(src.Target, vars)
			err := deployer.StreamRemoteLogs(streamCtx, s.sshPool, server, renderedSrc, redactor, func(line string) {
				sendEvent("log_line", map[string]any{
					"serverId":   server.ID,
					"serverName": server.Name,
					"time":       time.Now().Format("15:04:05"),
					"line":       line,
				})
			})
			if err != nil && streamCtx.Err() == nil {
				sendEvent("stream_error", map[string]any{
					"serverId":   server.ID,
					"serverName": server.Name,
					"error":      err.Error(),
				})
			}
		}(sv)
	}
	wg.Wait()
	cancel()
	<-heartbeatDone
}
