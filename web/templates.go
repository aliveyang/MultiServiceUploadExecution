package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"multi-service-deploy/config"
)

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	s.templatesMu.Lock()
	list, err := config.LoadTaskTemplates(s.workspaceDir)
	s.templatesMu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"templates": list,
	})
}

func (s *Server) handleSaveTemplates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Templates []config.TaskTemplate `json:"templates"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "模板 JSON 格式不正确")
		return
	}
	if req.Templates == nil {
		req.Templates = []config.TaskTemplate{}
	}

	s.templatesMu.Lock()
	err := config.SaveTaskTemplates(s.workspaceDir, req.Templates)
	s.templatesMu.Unlock()
	if err != nil {
		if errors.Is(err, config.ErrInvalidTemplate) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"templates": req.Templates,
	})
}

func (s *Server) handleResetTemplates(w http.ResponseWriter, r *http.Request) {
	defaults := config.DefaultTaskTemplates()
	s.templatesMu.Lock()
	err := config.SaveTaskTemplates(s.workspaceDir, defaults)
	s.templatesMu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"templates": defaults,
	})
}
