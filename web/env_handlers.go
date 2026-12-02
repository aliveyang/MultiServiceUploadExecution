package web

import (
	"encoding/json"
	"net/http"
	"os"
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
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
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
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止删除环境")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := config.DeleteEnv(s.workspaceDir, id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.getCurrentEnv() == id {
		if envs, err := config.ListEnvs(s.workspaceDir); err == nil && len(envs) > 0 {
			s.SetCurrentEnv(envs[0].ID)
			s.persistActiveEnv(envs[0].ID)
		}
	}
	envs, _ := config.ListEnvs(s.workspaceDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"envs":   envs,
		"active": s.getCurrentEnv(),
	})
}

func (s *Server) handleSelectEnv(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止切换环境")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	p, err := config.GetEnvPath(s.workspaceDir, id)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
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
	p, envID := s.resolveEnvPath(r)
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil {
		if os.IsNotExist(err) {
			cfg = config.DefaultEnvConfig(envID, envID, config.EnvLevelTest)
			_ = config.SaveEnvConfig(p, cfg)
		} else {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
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
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	sanitized := config.SanitizeForExport(cfg)
	w.Header().Set("Content-Disposition", "attachment; filename="+envID+"-export.json")
	writeJSON(w, http.StatusOK, sanitized)
}

func (s *Server) handleImportEnv(w http.ResponseWriter, r *http.Request) {
	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，禁止导入覆写当前环境")
		return
	}
	p, envID := s.resolveEnvPath(r)
	var incoming config.EnvConfig
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, "导入 JSON 格式无效: "+err.Error())
		return
	}
	// 导入时也做掩码/原密码兼容：如果导入文件本身凭据为空（脱敏导出文件），保留当前已有同名/同主机凭据或允许待补填
	if orig, err := config.LoadRawEnvConfig(p); err == nil && orig != nil {
		config.MergePreservingSecrets(orig, &incoming)
	}
	// 导入允许服务器暂无密码（提醒用户补填）：临时跳过空凭据校验？保持规范校验或由前端引导补填；
	// 为了安全导入同事分享的配置（password 为空），若某台服务器 password 与 privateKeyPath 均为空，补一个占位提示或保留合法校验。
	// 若导入的是脱敏文件，为了立即可保存并在 UI 标红提示「待补填密码」，仅对真正执行时要求凭据，或在导入时允许保留已有凭据。
	// 这里若 ValidateAndNormalize 报缺凭据，先按 ID 回填当前环境已配的凭据，仍为空则给出明确提示。
	if err := config.SaveEnvConfig(p, &incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.System("已导入配置到环境 [%s]", envID)
	writeJSON(w, http.StatusOK, config.MaskConfig(&incoming))
}
