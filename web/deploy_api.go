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

type deployOverride struct {
	SkipStepIDs []string  `json:"skipStepIds,omitempty"`
	ServerIDs   *[]string `json:"serverIds,omitempty"`
}

type deployRequest struct {
	EnvID       string                    `json:"env"`
	PresetID    string                    `json:"presetId,omitempty"`
	TaskIDs     []string                  `json:"taskIds,omitempty"`
	Stages      [][]string                `json:"stages,omitempty"`
	Overrides   map[string]deployOverride `json:"overrides,omitempty"`
	Note        string                    `json:"note,omitempty"`
	Strategy    string                    `json:"strategy,omitempty"`
	ProdConfirm string                    `json:"prodConfirm,omitempty"`
}

func verifyProdConfirm(cfg *config.EnvConfig, envID, confirm string) error {
	if cfg == nil || cfg.Meta.Level != config.EnvLevelProd {
		return nil
	}
	c := strings.TrimSpace(confirm)
	if c != "" && (c == envID || c == strings.TrimSpace(cfg.Meta.Name)) {
		return nil
	}
	return fmt.Errorf("生产环境安全保护：请输入环境名称 %q 或标识 %q 确认发布", cfg.Meta.Name, envID)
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

	if err := verifyProdConfirm(cfg, envID, req.ProdConfirm); err != nil {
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
	plan.WorkspaceRoot = strings.TrimSpace(s.currentSettings().WorkspaceRoot)
	plan.WaitCanaryContinue = s.waitCanaryContinue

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
		EnvID          string `json:"env"`
		RunID          string `json:"runId"`
		IncludeSkipped *bool  `json:"includeSkipped,omitempty"`
		ProdConfirm    string `json:"prodConfirm,omitempty"`
		Note           string `json:"note,omitempty"`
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
		} else {
			s.runMu.RLock()
			if s.currentRun != nil && s.currentRun.EnvID == envID && s.currentRun.ID == runID {
				prev = s.currentRun.Clone()
			}
			s.runMu.RUnlock()
		}
	} else {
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

	if err := verifyProdConfirm(cfg, envID, req.ProdConfirm); err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	includeSkipped := req.IncludeSkipped == nil || *req.IncludeSkipped
	plan, err := deployer.BuildRetryPlanWithOptions(cfg, prev, deployer.RetryOptions{
		MaxWorkers:           s.effectiveMaxWorkers(),
		IncludeSkippedStages: includeSkipped,
	})
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.MaxPerServer = s.effectiveMaxPerServer()
	plan.WorkspaceRoot = strings.TrimSpace(s.currentSettings().WorkspaceRoot)
	plan.WaitCanaryContinue = s.waitCanaryContinue
	if note := strings.TrimSpace(req.Note); note != "" {
		plan.Note = note
	}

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

func (s *Server) handleDeployRollback(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "当前已有发布任务正在执行，请等待完成或先中止")
		return
	}
	var req struct {
		EnvID       string `json:"env"`
		RunID       string `json:"runId"`
		ProdConfirm string `json:"prodConfirm,omitempty"`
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
		} else {
			s.runMu.RLock()
			if s.currentRun != nil && s.currentRun.EnvID == envID && s.currentRun.ID == runID {
				prev = s.currentRun.Clone()
			}
			s.runMu.RUnlock()
		}
	} else {
		s.runMu.RLock()
		if s.currentRun != nil && s.currentRun.EnvID == envID {
			prev = s.currentRun.Clone()
		}
		s.runMu.RUnlock()
	}
	if prev == nil {
		writeJSONError(w, http.StatusNotFound, "未找到可回滚的历史发布记录")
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
	if err := verifyProdConfirm(cfg, envID, req.ProdConfirm); err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan, err := deployer.BuildRollbackPlan(cfg, prev, s.effectiveMaxWorkers())
	if err != nil {
		s.configMu.RUnlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.MaxPerServer = s.effectiveMaxPerServer()
	plan.WorkspaceRoot = strings.TrimSpace(s.currentSettings().WorkspaceRoot)
	plan.WaitCanaryContinue = s.waitCanaryContinue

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

func (s *Server) handleDeployPreflight(w http.ResponseWriter, r *http.Request) {
	var req deployRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "预检请求 JSON 解析失败: "+err.Error())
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
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	plan, err := buildRunPlanFromRequest(cfg, envID, req, s.effectiveMaxWorkers())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.WorkspaceRoot = strings.TrimSpace(s.currentSettings().WorkspaceRoot)

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	report := deployer.PreflightCheck(ctx, cfg, plan)
	writeJSON(w, http.StatusOK, map[string]any{
		"report": report,
	})
}

func (s *Server) waitCanaryContinue(ctx context.Context, _ deployer.CanaryWaitingPayload) error {
	ch := make(chan struct{})
	s.canaryMu.Lock()
	for s.canaryCh != nil {
		prev := s.canaryCh
		s.canaryMu.Unlock()
		select {
		case <-prev:
		case <-ctx.Done():
			return fmt.Errorf("金丝雀确认已取消")
		}
		s.canaryMu.Lock()
	}
	s.canaryCh = ch
	s.canaryMu.Unlock()

	defer func() {
		s.canaryMu.Lock()
		if s.canaryCh == ch {
			s.canaryCh = nil
		}
		s.canaryMu.Unlock()
	}()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("金丝雀确认已取消")
	}
}

func (s *Server) handleDeployCanaryContinue(w http.ResponseWriter, r *http.Request) {
	if !s.isDeploying.Load() {
		writeJSONError(w, http.StatusBadRequest, "当前没有正在执行的发布任务")
		return
	}
	s.canaryMu.Lock()
	ch := s.canaryCh
	s.canaryCh = nil
	s.canaryMu.Unlock()
	if ch == nil {
		writeJSONError(w, http.StatusBadRequest, "当前没有等待金丝雀确认的节点")
		return
	}
	close(ch)
	logger.System("已收到金丝雀放行指令，继续发布其余服务器")
	writeJSON(w, http.StatusOK, map[string]string{"status": "resumed"})
}

func (s *Server) startPlanAsync(plan *deployer.RunPlan) error {
	if !s.isDeploying.CompareAndSwap(false, true) {
		return fmt.Errorf("当前已有发布任务正在执行，请等待完成或先中止")
	}

	envLock, lockErr := config.AcquireEnvDeployLock(s.workspaceDir, plan.EnvID)
	if lockErr != nil {
		s.isDeploying.Store(false)
		return lockErr
	}

	s.deployMu.Lock()
	select {
	case <-s.shutdownCh:
		s.deployMu.Unlock()
		envLock.Release()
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
	s.currentLogs = make(map[string]*logRingBuffer)
	s.currentTruncated = make(map[string]bool)
	s.runMu.Unlock()

	if plan.SSHPool == nil {
		plan.SSHPool = s.sshPool
	}
	plan.OnEvent = func(ev deployer.RunEvent) {
		s.recordRunEvent(ev)
		collector.observe(ev)
		s.hub.BroadcastEvent(ev.Type, ev.Payload)
	}

	go func() {
		var finalSnap *deployer.RunRecord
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
					finalSnap = snap
					s.hub.BroadcastEvent(deployer.EventRunFinished, snap)
				}
			}
			s.deployMu.Lock()
			s.deployCancel = nil
			s.deployMu.Unlock()
			cancel()
			s.history.end(collector)
			envLock.Release()
			s.isDeploying.Store(false)
			if s.OnRunFinished != nil && finalSnap != nil {
				go s.OnRunFinished(finalSnap)
			}
		}()

		snap, err := deployer.ExecutePlan(runCtx, plan)
		finalSnap = snap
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
						if len(p.Backups) > 0 {
							node.Steps[j].Backups = append([]deployer.BackupRecord(nil), p.Backups...)
						}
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
	case deployer.EventCanaryWaiting:
		if p, ok := ev.Payload.(deployer.CanaryWaitingPayload); ok && s.currentRun != nil {
			s.currentRun.CanaryPaused = true
			s.currentRun.CanaryMessage = p.Message
		}
	case deployer.EventCanaryResumed:
		if s.currentRun != nil {
			s.currentRun.CanaryPaused = false
			s.currentRun.CanaryMessage = ""
		}
	case deployer.EventStepLog:
		if p, ok := ev.Payload.(deployer.StepLogPayload); ok {
			rb := s.currentLogs[p.NodeKey]
			if rb == nil {
				rb = newLogRingBuffer(maxStepLogsPerNode)
				s.currentLogs[p.NodeKey] = rb
			}
			rb.Append(p)
			if rb.Truncated() {
				s.currentTruncated[p.NodeKey] = true
			}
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
	for k, rb := range s.currentLogs {
		logsSnap[k] = rb.Slice()
	}
	truncSnap := make(map[string]bool, len(s.currentTruncated))
	for k, v := range s.currentTruncated {
		if v {
			truncSnap[k] = true
		}
	}
	s.runMu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"running":        s.isDeploying.Load(),
		"seq":            s.hub.CurrentSeq(),
		"run":            runSnap,
		"logs":           logsSnap,
		"truncatedNodes": truncSnap,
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

	srv, err := s.resolveServerConfigForRequest(r, req.Server)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if req.Server.ConnectTimeout <= 0 {
		srv.ConnectTimeout = 10
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(srv.ConnectTimeout+6)*time.Second)
	defer cancel()

	res := deployer.InspectServer(ctx, srv)
	if !res.OK {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": res.Error,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"latencyMs":   res.LatencyMs,
		"fingerprint": res.Fingerprint,
		"osInfo":      res.OSInfo,
		"diskUsage":   res.DiskUsage,
		"diskAvail":   res.DiskAvail,
	})
}

func (s *Server) handleTestAllServers(w http.ResponseWriter, r *http.Request) {
	envPath, _ := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadEnvConfig(envPath)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	results := make([]deployer.ServerInspectResult, len(cfg.Servers))
	sem := make(chan struct{}, s.effectiveMaxWorkers())
	var wg sync.WaitGroup
	for i, srv := range cfg.Servers {
		wg.Add(1)
		go func(idx int, sc config.ServerConfig) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.Context().Done():
				results[idx] = deployer.ServerInspectResult{ServerID: sc.ID, ServerName: sc.Name, Host: sc.Host, Error: "探测被取消"}
				return
			}
			timeout := sc.ConnectTimeout
			if timeout <= 0 {
				timeout = 10
			}
			cCtx, cancel := context.WithTimeout(r.Context(), time.Duration(timeout+6)*time.Second)
			results[idx] = deployer.InspectServer(cCtx, sc)
			cancel()
		}(i, srv)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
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
	strategyNorm, ok := config.NormalizeDeployStrategy(req.Strategy)
	if !ok {
		return nil, fmt.Errorf("不支持的发布策略 %q（可选: parallel | rolling | canary）", req.Strategy)
	}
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
		RunID:        deployer.NewRunID(),
		EnvID:        envID,
		EnvName:      cfg.Meta.Name,
		EnvLevel:     cfg.Meta.Level,
		EnvVars:      cfg.Variables,
		SecretValues: config.CollectSecretValues(cfg),
		Note:         strings.TrimSpace(req.Note),
		Trigger:      "web",
		Strategy:     strategyNorm,
		Stages:       stages,
		MaxWorkers:   maxWorkers,
		Overrides:    overridesCopy,
	}, nil
}
