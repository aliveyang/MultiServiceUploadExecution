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

	if orig, err := config.LoadRawEnvConfig(p); err == nil && orig != nil {
		config.MergePreservingSecrets(orig, &incoming)
	}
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

func (s *Server) handleImportEnv(w http.ResponseWriter, r *http.Request) {
	p, envID := s.resolveEnvPath(r)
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
	// 导入时保留同一服务器 ID 的原掩码凭据；脱敏导出的空凭据字段留空等待补填
	if orig, err := config.LoadRawEnvConfig(p); err == nil && orig != nil {
		config.MergePreservingSecrets(orig, &incoming)
	}
	if err := config.SaveEnvConfig(p, &incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.System("已导入配置到环境 [%s]", envID)
	writeJSON(w, http.StatusOK, config.MaskConfig(&incoming))
}
