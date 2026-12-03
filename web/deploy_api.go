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

type deployOverride struct {
	SkipStepIDs []string  `json:"skipStepIds,omitempty"`
	ServerIDs   *[]string `json:"serverIds,omitempty"`
}

type deployRequest struct {
	EnvID     string                    `json:"env"`
	PresetID  string                    `json:"presetId,omitempty"`
	TaskIDs   []string                  `json:"taskIds,omitempty"`
	Stages    [][]string                `json:"stages,omitempty"`
	Overrides map[string]deployOverride `json:"overrides,omitempty"`
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var req deployRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "发布请求 JSON 解析失败: "+err.Error())
			return
		}
	}

	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		_, envID = s.resolveEnvPath(r)
	}
	envPath, err := config.GetEnvPath(s.workspaceDir, envID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	plan, err := buildRunPlanFromRequest(cfg, envID, req, s.effectiveMaxWorkers())
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.MaxPerServer = s.effectiveMaxPerServer()

	err = s.startPlanAsync(plan)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "started",
		"runId":  plan.RunID,
		"env":    envID,
	})
}

func (s *Server) handleDeployRetry(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "当前已有发布任务正在执行，请等待完成或先中止")
		return
	}
	var req struct {
		EnvID string `json:"env"`
		RunID string `json:"runId"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
			return
		}
	}
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		_, envID = s.resolveEnvPath(r)
	}

	var prev *deployer.RunRecord
	if runID := strings.TrimSpace(req.RunID); runID != "" {
		if !runIDPattern.MatchString(runID) {
			writeJSONError(w, http.StatusBadRequest, "无效的发布记录编号")
			return
		}
		if loaded, _, err := loadRunDetail(s.workspaceDir, envID, runID); err == nil {
			prev = loaded
		}
	}
	if prev == nil {
		s.runMu.RLock()
		if s.currentRun != nil && s.currentRun.EnvID == envID {
			prev = s.currentRun.Clone()
		}
		s.runMu.RUnlock()
	}
	if prev == nil {
		writeJSONError(w, http.StatusNotFound, "未找到可重试的历史发布记录")
		return
	}

	envPath, err := config.GetEnvPath(s.workspaceDir, envID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	plan, err := deployer.BuildRetryPlan(cfg, prev, s.effectiveMaxWorkers())
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.MaxPerServer = s.effectiveMaxPerServer()

	err = s.startPlanAsync(plan)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "started",
		"runId":  plan.RunID,
		"env":    envID,
	})
}

func (s *Server) startPlanAsync(plan *deployer.RunPlan) error {
	if !s.isDeploying.CompareAndSwap(false, true) {
		return fmt.Errorf("当前已有发布任务正在执行，请等待完成或先中止")
	}

	s.deployMu.Lock()
	select {
	case <-s.shutdownCh:
		s.deployMu.Unlock()
		s.isDeploying.Store(false)
		return fmt.Errorf("发布台正在关闭，无法启动新发布任务")
	default:
	}
	parentCtx := s.baseCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	s.deployCancel = cancel
	s.deployMu.Unlock()

	collector := s.history.begin(plan.EnvID, plan.RunID)

	// 重置内存态当前运行缓存
	s.runMu.Lock()
	s.currentRun = nil
	s.currentNodeIdx = make(map[string]int)
	s.currentLogs = make(map[string][]deployer.StepLogPayload)
	s.runMu.Unlock()

	plan.OnEvent = func(ev deployer.RunEvent) {
		s.recordRunEvent(ev)
		collector.observe(ev)
		s.hub.BroadcastEvent(ev.Type, ev.Payload)
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("发布任务发生异常崩溃: %v", r)
				s.runMu.Lock()
				var snap *deployer.RunRecord
				if s.currentRun != nil {
					s.currentRun.Status = deployer.StatusFailed
					if s.currentRun.End.IsZero() {
						s.currentRun.End = time.Now()
						s.currentRun.DurationMs = s.currentRun.End.Sub(s.currentRun.Start).Milliseconds()
					}
					snap = s.currentRun.Clone()
				}
				s.runMu.Unlock()
				if snap != nil {
					s.hub.BroadcastEvent(deployer.EventRunFinished, snap)
				}
			}
			s.deployMu.Lock()
			s.deployCancel = nil
			s.deployMu.Unlock()
			cancel()
			s.history.end(collector)
			s.isDeploying.Store(false)
		}()

		_, err := deployer.ExecutePlan(runCtx, plan)
		if err != nil {
			logger.Error("发布调度失败: %v", err)
		}
	}()

	return nil
}

func (s *Server) recordRunEvent(ev deployer.RunEvent) {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	switch ev.Type {
	case deployer.EventRunStarted, deployer.EventRunFinished:
		if rec, ok := ev.Payload.(*deployer.RunRecord); ok && rec != nil {
			cp := rec.Clone()
			s.currentRun = cp
			idxMap := make(map[string]int, len(cp.Nodes))
			for i := range cp.Nodes {
				idxMap[cp.Nodes[i].NodeKey] = i
			}
			s.currentNodeIdx = idxMap
		}
	case deployer.EventNodeStarted:
		if p, ok := ev.Payload.(deployer.NodeStartedPayload); ok && s.currentRun != nil {
			if idx, exists := s.currentNodeIdx[p.NodeKey]; exists {
				s.currentRun.Nodes[idx].Status = deployer.StatusRunning
			}
		}
	case deployer.EventStepStarted:
		if p, ok := ev.Payload.(deployer.StepStartedPayload); ok && s.currentRun != nil {
			if idx, exists := s.currentNodeIdx[p.NodeKey]; exists {
				node := &s.currentRun.Nodes[idx]
				for j := range node.Steps {
					if node.Steps[j].StepID == p.StepID {
						node.Steps[j].Status = deployer.StatusRunning
						break
					}
				}
			}
		}
	case deployer.EventStepFinished:
		if p, ok := ev.Payload.(deployer.StepFinishedPayload); ok && s.currentRun != nil {
			if idx, exists := s.currentNodeIdx[p.NodeKey]; exists {
				node := &s.currentRun.Nodes[idx]
				for j := range node.Steps {
					if node.Steps[j].StepID == p.StepID {
						node.Steps[j].Status = p.Status
						node.Steps[j].DurationMs = p.DurationMs
						node.Steps[j].Error = p.Error
						if p.Status == deployer.StatusFailed || p.Status == deployer.StatusCanceled {
							for k := j + 1; k < len(node.Steps); k++ {
								if node.Steps[k].Status == deployer.StatusPending {
									node.Steps[k].Status = deployer.StatusSkipped
								}
							}
						}
						break
					}
				}
			}
		}
	case deployer.EventNodeFinished:
		if p, ok := ev.Payload.(deployer.NodeFinishedPayload); ok && s.currentRun != nil {
			if idx, exists := s.currentNodeIdx[p.NodeKey]; exists {
				node := &s.currentRun.Nodes[idx]
				node.Status = p.Status
				node.DurationMs = p.DurationMs
				node.FailedStepID = p.FailedStepID
				node.Error = p.Error
				if p.Status == deployer.StatusSkipped || p.Status == deployer.StatusCanceled {
					for k := range node.Steps {
						if node.Steps[k].Status == deployer.StatusPending {
							node.Steps[k].Status = deployer.StatusSkipped
						}
					}
				}
			}
		}
	case deployer.EventStepLog:
		if p, ok := ev.Payload.(deployer.StepLogPayload); ok {
			s.currentLogs[p.NodeKey] = appendCappedLogs(s.currentLogs[p.NodeKey], p, maxStepLogsPerNode)
		}
	}
}

func (s *Server) handleDeployCancel(w http.ResponseWriter, r *http.Request) {
	if !s.isDeploying.Load() {
		writeJSONError(w, http.StatusBadRequest, "当前没有正在执行的发布任务")
		return
	}
	s.deployMu.Lock()
	cancelFn := s.deployCancel
	s.deployMu.Unlock()
	if cancelFn != nil {
		cancelFn()
		logger.System("已发送发布中止信号")
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "canceling"})
}

func (s *Server) handleDeployCurrent(w http.ResponseWriter, r *http.Request) {
	s.runMu.RLock()
	runSnap := s.currentRun.Clone()
	logsSnap := make(map[string][]deployer.StepLogPayload, len(s.currentLogs))
	for k, v := range s.currentLogs {
		logsSnap[k] = append([]deployer.StepLogPayload(nil), v...)
	}
	s.runMu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"running": s.isDeploying.Load(),
		"run":     runSnap,
		"logs":    logsSnap,
	})
}

func (s *Server) handleTestServer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server config.ServerConfig `json:"server"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	p, _ := s.resolveEnvPath(r)
	s.configMu.RLock()
	orig, err := config.LoadRawEnvConfig(p)
	s.configMu.RUnlock()
	tmpCfg := &config.EnvConfig{Servers: []config.ServerConfig{req.Server}}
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
	if strings.TrimSpace(srv.Host) == "" || strings.TrimSpace(srv.Username) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请先填写服务器地址和登录用户名"})
		return
	}
	if srv.Password == "" && strings.TrimSpace(srv.PrivateKeyPath) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请先填写登录密码或选择私钥文件"})
		return
	}
	if srv.Port <= 0 {
		srv.Port = 22
	}
	if srv.ConnectTimeout <= 0 {
		srv.ConnectTimeout = 10
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(srv.ConnectTimeout+3)*time.Second)
	defer cancel()

	lat, fp, err := deployer.TestSSHConnectivity(ctx, srv, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"latencyMs":   lat,
		"fingerprint": fp,
	})
}

func (s *Server) effectiveMaxWorkers() int {
	st := s.currentSettings()
	if st.MaxWorkers > 0 {
		return st.MaxWorkers
	}
	return config.DefaultMaxWorkers
}

func (s *Server) effectiveMaxPerServer() int {
	st := s.currentSettings()
	return st.EffectiveMaxPerServer()
}

func buildRunPlanFromRequest(cfg *config.EnvConfig, envID string, req deployRequest, maxWorkers int) (*deployer.RunPlan, error) {
	var rawStages [][]string
	switch {
	case len(req.Stages) > 0:
		rawStages = req.Stages
	case strings.TrimSpace(req.PresetID) != "":
		preset := cfg.FindPreset(req.PresetID)
		if preset == nil {
			return nil, fmt.Errorf("组合 %q 不存在", req.PresetID)
		}
		for _, st := range preset.Stages {
			if len(st.TaskIDs) > 0 {
				rawStages = append(rawStages, st.TaskIDs)
			}
		}
	case len(req.TaskIDs) > 0:
		rawStages = [][]string{req.TaskIDs}
	default:
		all := make([]string, 0, len(cfg.Tasks))
		for _, t := range cfg.Tasks {
			all = append(all, t.ID)
		}
		if len(all) > 0 {
			rawStages = [][]string{all}
		}
	}

	if len(rawStages) == 0 {
		return nil, fmt.Errorf("未选中任何可发布的任务")
	}

	stages := make([][]deployer.PlanTask, 0, len(rawStages))
	for _, taskIDs := range rawStages {
		pts := make([]deployer.PlanTask, 0, len(taskIDs))
		for _, tid := range taskIDs {
			t := cfg.FindTask(tid)
			if t == nil {
				return nil, fmt.Errorf("任务 %q 不存在", tid)
			}
			ov := req.Overrides[tid]
			skipSet := make(map[string]bool, len(ov.SkipStepIDs))
			for _, sid := range ov.SkipStepIDs {
				skipSet[sid] = true
			}
			srvIDs := t.ServerIDs
			if ov.ServerIDs != nil {
				srvIDs = *ov.ServerIDs
			}
			seenSrv := make(map[string]bool, len(srvIDs))
			srvs := make([]config.ServerConfig, 0, len(srvIDs))
			for _, sid := range srvIDs {
				if seenSrv[sid] {
					continue
				}
				seenSrv[sid] = true
				srv := cfg.FindServer(sid)
				if srv == nil {
					return nil, fmt.Errorf("任务 %q 绑定的服务器 %q 不存在", t.Name, sid)
				}
				if srv.Password == "" && strings.TrimSpace(srv.PrivateKeyPath) == "" {
					return nil, fmt.Errorf("服务器 %q 尚未配置密码或私钥，请先到服务器池补填", srv.Name)
				}
				srvs = append(srvs, *srv)
			}
			// 检查任务是否至少有一个可执行节点（含本机步骤或目标机）
			hasLocalStep := false
			for _, st := range t.Steps {
				if st.IsEnabled() && !skipSet[st.ID] && st.Type == config.StepLocalCmd && st.IsRunOnce() {
					hasLocalStep = true
					break
				}
			}
			if len(srvs) == 0 && !hasLocalStep {
				return nil, fmt.Errorf("任务 %q 未绑定目标服务器", t.Name)
			}
			pts = append(pts, deployer.PlanTask{
				Task:        *t,
				Servers:     srvs,
				SkipStepIDs: skipSet,
			})
		}
		if len(pts) > 0 {
			stages = append(stages, pts)
		}
	}

	if len(stages) == 0 {
		return nil, fmt.Errorf("未选中任何有效任务")
	}

	var overridesCopy map[string]deployer.TaskOverrideRecord
	if len(req.Overrides) > 0 {
		overridesCopy = make(map[string]deployer.TaskOverrideRecord, len(req.Overrides))
		for tid, ov := range req.Overrides {
			if len(ov.SkipStepIDs) > 0 {
				overridesCopy[tid] = deployer.TaskOverrideRecord{
					SkipStepIDs: append([]string(nil), ov.SkipStepIDs...),
				}
			}
		}
		if len(overridesCopy) == 0 {
			overridesCopy = nil
		}
	}

	return &deployer.RunPlan{
		RunID:      deployer.NewRunID(),
		EnvID:      envID,
		EnvName:    cfg.Meta.Name,
		Stages:     stages,
		MaxWorkers: maxWorkers,
		Overrides:  overridesCopy,
	}, nil
}
