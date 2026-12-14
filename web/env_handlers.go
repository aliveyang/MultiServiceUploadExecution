package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

func (s *Server) handleListEnvs(w http.ResponseWriter, r *http.Request) {
	envs, err := config.ListEnvs(s.workspaceDir)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"envs":   envs,
		"active": s.getCurrentEnv(),
	})
}

func (s *Server) handleCreateEnv(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Level        string `json:"level"`
		CloneFrom    string `json:"cloneFrom"`
		ClearServers bool   `json:"clearServers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	cfg, err := config.CreateEnv(s.workspaceDir, req.ID, req.Name, req.Level, req.CloneFrom, req.ClearServers)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	trimmedID := strings.TrimSpace(req.ID)
	if !s.isDeploying.Load() && config.IsValidEnvID(trimmedID) {
		s.SetCurrentEnv(trimmedID)
		s.persistActiveEnv(trimmedID)
	}
	envs, _ := config.ListEnvs(s.workspaceDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"env":    config.MaskConfig(cfg),
		"envs":   envs,
		"active": s.getCurrentEnv(),
	})
}

func (s *Server) handleUpdateEnvMeta(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	p, err := config.GetEnvPath(s.workspaceDir, id)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Name        string `json:"name"`
		Level       string `json:"level"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			writeJSONError(w, http.StatusNotFound, "指定环境不存在")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		cfg.Meta.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Level) != "" {
		cfg.Meta.Level = strings.TrimSpace(req.Level)
	}
	cfg.Meta.Description = strings.TrimSpace(req.Description)
	cfg.Revision++
	_ = config.CreateEnvSnapshot(s.workspaceDir, id)
	if err := config.SaveEnvConfig(p, cfg); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "meta": cfg.Meta})
}

func (s *Server) handleDeleteEnv(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止删除环境")
		return
	}
	if err := config.DeleteEnv(s.workspaceDir, id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 同步清理该环境的隔离目录（history/），防止重建同名环境时旧数据复活
	if config.IsValidEnvID(id) {
		_ = os.RemoveAll(filepath.Join(s.workspaceDir, id))
	}
	envs, _ := config.ListEnvs(s.workspaceDir)
	if s.getCurrentEnv() == id && len(envs) > 0 {
		s.SetCurrentEnv(envs[0].ID)
		s.persistActiveEnv(envs[0].ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"envs":   envs,
		"active": s.getCurrentEnv(),
	})
}

func (s *Server) handleSelectEnv(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	p, err := config.GetEnvPath(s.workspaceDir, id)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止切换环境")
		return
	}
	if _, err := os.Stat(p); err != nil {
		writeJSONError(w, http.StatusNotFound, "指定环境不存在")
		return
	}
	s.SetCurrentEnv(id)
	s.persistActiveEnv(id)
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active": id,
		"config": config.MaskConfig(cfg),
	})
}

func (s *Server) handleGetEnv(w http.ResponseWriter, r *http.Request) {
	explicitEnv := strings.TrimSpace(r.URL.Query().Get("env")) != "" || strings.TrimSpace(r.Header.Get("X-Env-ID")) != ""
	p, envID := s.resolveEnvPath(r)

	s.configMu.RLock()
	if _, statErr := os.Stat(p); statErr != nil {
		s.configMu.RUnlock()
		if os.IsNotExist(statErr) {
			if explicitEnv {
				writeJSONError(w, http.StatusNotFound, fmt.Sprintf("环境 %q 不存在", envID))
				return
			}
			s.configMu.Lock()
			var cfg *config.EnvConfig
			if _, reStatErr := os.Stat(p); os.IsNotExist(reStatErr) {
				cfg = config.DefaultEnvConfig(envID, envID, config.EnvLevelTest)
				_ = config.SaveEnvConfig(p, cfg)
			} else {
				cfg, _ = config.LoadRawEnvConfig(p)
			}
			s.configMu.Unlock()
			if cfg == nil {
				cfg = config.DefaultEnvConfig(envID, envID, config.EnvLevelTest)
			}
			w.Header().Set("X-Env-ID", envID)
			writeJSON(w, http.StatusOK, config.MaskConfig(cfg))
			return
		}
		writeJSONError(w, http.StatusInternalServerError, statErr.Error())
		return
	}
	cfg, err := config.LoadRawEnvConfig(p)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("X-Env-ID", envID)
	writeJSON(w, http.StatusOK, config.MaskConfig(cfg))
}

func (s *Server) handleSaveEnv(w http.ResponseWriter, r *http.Request) {
	p, envID := s.resolveEnvPath(r)
	var incoming config.EnvConfig
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, "配置 JSON 解析失败: "+err.Error())
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，暂不允许修改环境配置")
		return
	}

	var nextRevision int64 = 1
	if orig, err := config.LoadRawEnvConfig(p); err == nil && orig != nil {
		if orig.Revision > 0 && incoming.Revision != orig.Revision {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":           "配置已被其他标签页或进程更新，请刷新后再保存以防覆盖",
				"code":            "revision_conflict",
				"currentRevision": orig.Revision,
			})
			return
		}
		config.MergePreservingSecrets(orig, &incoming)
		nextRevision = orig.Revision + 1
	}
	incoming.Revision = nextRevision
	_ = config.CreateEnvSnapshot(s.workspaceDir, envID)
	if err := config.SaveEnvConfig(p, &incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("X-Env-ID", envID)
	writeJSON(w, http.StatusOK, config.MaskConfig(&incoming))
}

func (s *Server) handleExportEnv(w http.ResponseWriter, r *http.Request) {
	p, envID := s.resolveEnvPath(r)
	s.configMu.RLock()
	cfg, err := config.LoadRawEnvConfig(p)
	s.configMu.RUnlock()
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	sanitized := config.SanitizeForExport(cfg)
	w.Header().Set("Content-Disposition", "attachment; filename="+envID+"-export.json")
	writeJSON(w, http.StatusOK, sanitized)
}

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	_, envID := s.resolveEnvPath(r)
	list, err := config.ListEnvSnapshots(s.workspaceDir, envID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": list})
}

func (s *Server) handleRestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	p, envID := s.resolveEnvPath(r)
	snapID := strings.TrimSpace(r.PathValue("id"))

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，暂不允许恢复配置快照")
		return
	}
	snapCfg, err := config.LoadEnvSnapshot(s.workspaceDir, envID, snapID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	var nextRevision int64 = 1
	if orig, err := config.LoadRawEnvConfig(p); err == nil && orig != nil {
		// 恢复配置编排时保留当前环境的真实凭据
		for i := range snapCfg.Servers {
			if snapCfg.Servers[i].Password == "" {
				snapCfg.Servers[i].Password = config.SecretMask
			}
			if snapCfg.Servers[i].Passphrase == "" {
				snapCfg.Servers[i].Passphrase = config.SecretMask
			}
		}
		for _, k := range snapCfg.SecretVarKeys {
			if snapCfg.Variables[k] == "" {
				snapCfg.Variables[k] = config.SecretMask
			}
		}
		config.MergePreservingSecrets(orig, snapCfg)
		nextRevision = orig.Revision + 1
	}
	snapCfg.Revision = nextRevision
	_ = config.CreateEnvSnapshot(s.workspaceDir, envID)
	if err := config.SaveEnvConfig(p, snapCfg); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, config.MaskConfig(snapCfg))
}

func (s *Server) handleImportEnv(w http.ResponseWriter, r *http.Request) {
	p, envID := s.resolveEnvPath(r)
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	var incoming config.EnvConfig
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, "导入 JSON 格式无效: "+err.Error())
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止导入覆写当前环境")
		return
	}

	orig, origErr := config.LoadRawEnvConfig(p)
	var finalCfg *config.EnvConfig
	if mode == "merge" && origErr == nil && orig != nil {
		finalCfg = mergeEnvConfigPreserveLocal(orig, &incoming)
	} else {
		// 覆盖导入时保留同一服务器 ID 的原掩码凭据；脱敏导出的空凭据字段留空等待补填
		if origErr == nil && orig != nil {
			config.MergePreservingSecrets(orig, &incoming)
		}
		finalCfg = &incoming
	}

	if origErr == nil && orig != nil {
		finalCfg.Revision = orig.Revision + 1
	} else {
		finalCfg.Revision = 1
	}
	_ = config.CreateEnvSnapshot(s.workspaceDir, envID)
	if err := config.SaveEnvConfig(p, finalCfg); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.System("已导入配置到环境 [%s] (mode=%s)", envID, mode)
	writeJSON(w, http.StatusOK, config.MaskConfig(finalCfg))
}

// mergeEnvConfigPreserveLocal 增量合并导入配置：保留当前环境的服务器池及已有任务的服务器绑定与本地目录
func mergeEnvConfigPreserveLocal(orig, incoming *config.EnvConfig) *config.EnvConfig {
	merged := *orig
	srvExists := make(map[string]bool, len(orig.Servers))
	merged.Servers = append([]config.ServerConfig(nil), orig.Servers...)
	for _, sv := range orig.Servers {
		srvExists[sv.ID] = true
	}
	for _, sv := range incoming.Servers {
		if sv.ID != "" && !srvExists[sv.ID] {
			srvExists[sv.ID] = true
			if sv.Password == config.SecretMask {
				sv.Password = ""
			}
			if sv.Passphrase == config.SecretMask {
				sv.Passphrase = ""
			}
			merged.Servers = append(merged.Servers, sv)
		}
	}

	vars := make(map[string]string, len(orig.Variables)+len(incoming.Variables))
	for k, v := range orig.Variables {
		vars[k] = v
	}
	for k, v := range incoming.Variables {
		vars[k] = v
	}
	merged.Variables = vars

	origTaskIdx := make(map[string]int, len(orig.Tasks))
	merged.Tasks = append([]config.TaskConfig(nil), orig.Tasks...)
	for i, t := range orig.Tasks {
		origTaskIdx[t.ID] = i
	}
	for _, incT := range incoming.Tasks {
		if idx, ok := origTaskIdx[incT.ID]; ok {
			existing := merged.Tasks[idx]
			incT.ServerIDs = existing.ServerIDs
			if strings.TrimSpace(existing.WorkDir) != "" {
				incT.WorkDir = existing.WorkDir
			}
			merged.Tasks[idx] = incT
		} else {
			filteredSrvs := make([]string, 0, len(incT.ServerIDs))
			for _, sid := range incT.ServerIDs {
				if srvExists[sid] {
					filteredSrvs = append(filteredSrvs, sid)
				}
			}
			incT.ServerIDs = filteredSrvs
			origTaskIdx[incT.ID] = len(merged.Tasks)
			merged.Tasks = append(merged.Tasks, incT)
		}
	}

	presetIdx := make(map[string]int, len(orig.Presets))
	merged.Presets = append([]config.PresetConfig(nil), orig.Presets...)
	for i, pr := range orig.Presets {
		presetIdx[pr.ID] = i
	}
	for _, pr := range incoming.Presets {
		if idx, ok := presetIdx[pr.ID]; ok {
			merged.Presets[idx] = pr
		} else {
			presetIdx[pr.ID] = len(merged.Presets)
			merged.Presets = append(merged.Presets, pr)
		}
	}
	return &merged
}

func (s *Server) handleSyncTasks(w http.ResponseWriter, r *http.Request) {
	_, srcEnvID := s.resolveEnvPath(r)
	var req struct {
		TargetEnv string   `json:"targetEnv"`
		TaskIDs   []string `json:"taskIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	targetEnv := strings.TrimSpace(req.TargetEnv)
	if !config.IsValidEnvID(targetEnv) {
		writeJSONError(w, http.StatusBadRequest, "目标环境标识无效")
		return
	}
	if targetEnv == srcEnvID {
		writeJSONError(w, http.StatusBadRequest, "目标环境不能与当前源环境相同")
		return
	}
	if len(req.TaskIDs) == 0 {
		writeJSONError(w, http.StatusBadRequest, "请先选择要同步的任务")
		return
	}

	srcPath, err := config.GetEnvPath(s.workspaceDir, srcEnvID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dstPath, err := config.GetEnvPath(s.workspaceDir, targetEnv)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，暂不允许跨环境同步任务")
		return
	}

	srcCfg, err := config.LoadRawEnvConfig(srcPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "读取源环境失败: "+err.Error())
		return
	}
	dstCfg, err := config.LoadRawEnvConfig(dstPath)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "目标环境不存在或配置损坏: "+err.Error())
		return
	}

	dstTaskIdx := make(map[string]int, len(dstCfg.Tasks))
	for i, t := range dstCfg.Tasks {
		dstTaskIdx[t.ID] = i
	}
	synced := 0
	for _, tid := range req.TaskIDs {
		srcTask := srcCfg.FindTask(tid)
		if srcTask == nil {
			continue
		}
		cp := *srcTask
		cp.Tags = append([]string(nil), srcTask.Tags...)
		cp.Steps = append([]config.StepConfig(nil), srcTask.Steps...)
		for j := range cp.Steps {
			if srcTask.Steps[j].Exclude != nil {
				cp.Steps[j].Exclude = append([]string(nil), srcTask.Steps[j].Exclude...)
			}
		}
		if idx, exists := dstTaskIdx[cp.ID]; exists {
			existing := dstCfg.Tasks[idx]
			cp.ServerIDs = existing.ServerIDs
			if strings.TrimSpace(existing.WorkDir) != "" {
				cp.WorkDir = existing.WorkDir
			}
			dstCfg.Tasks[idx] = cp
		} else {
			cp.ServerIDs = []string{}
			dstTaskIdx[cp.ID] = len(dstCfg.Tasks)
			dstCfg.Tasks = append(dstCfg.Tasks, cp)
		}
		synced++
	}
	if synced == 0 {
		writeJSONError(w, http.StatusBadRequest, "未在源环境中找到指定任务")
		return
	}
	if len(srcCfg.Variables) > 0 {
		if dstCfg.Variables == nil {
			dstCfg.Variables = make(map[string]string)
		}
		for k, v := range srcCfg.Variables {
			if _, exists := dstCfg.Variables[k]; !exists {
				dstCfg.Variables[k] = v
			}
		}
	}

	dstCfg.Revision++
	_ = config.CreateEnvSnapshot(s.workspaceDir, targetEnv)
	if err := config.SaveEnvConfig(dstPath, dstCfg); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.System("已将 %d 个任务从 [%s] 同步到 [%s]", synced, srcEnvID, targetEnv)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"synced": synced,
		"target": targetEnv,
	})
}
