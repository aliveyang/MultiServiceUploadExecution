package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

type settingsView struct {
	MaxWorkers        int    `json:"maxWorkers"`
	ListenAddr        string `json:"listenAddr"`
	ListenAddrSetting string `json:"listenAddrSetting"`
	ListenAddrRestart bool   `json:"listenAddrRestart"`
	AutoOpenBrowser   bool   `json:"autoOpenBrowser"`
	ListenAddrDefault string `json:"listenAddrDefault"`
	Theme             string `json:"theme"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.writeSettingsView(w)
	case http.MethodPost:
		s.saveSettings(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) currentSettings() config.Settings {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.Settings
}

func (s *Server) persistActiveEnv(envID string) {
	s.settingsMu.Lock()
	s.Settings.ActiveEnv = envID
	st := s.Settings
	s.settingsMu.Unlock()
	if err := config.SaveSettings(s.workspaceDir, &st); err != nil {
		logger.Error("保存活动环境失败: %v", err)
	}
}

func (s *Server) writeSettingsView(w http.ResponseWriter) {
	st := s.currentSettings()
	view := settingsView{
		MaxWorkers:        st.MaxWorkers,
		ListenAddr:        s.addr,
		ListenAddrSetting: strings.TrimSpace(st.ListenAddr),
		AutoOpenBrowser:   st.AutoOpenBrowser == nil || *st.AutoOpenBrowser,
		ListenAddrDefault: config.DefaultListenAddr,
		Theme:             st.Theme,
	}
	if view.MaxWorkers <= 0 {
		view.MaxWorkers = config.DefaultMaxWorkers
	}
	if view.Theme == "" {
		view.Theme = config.DefaultTheme
	}
	view.ListenAddrRestart = view.ListenAddrSetting != "" && view.ListenAddrSetting != s.addr
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var req config.Settings
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "设置 JSON 解析失败")
		return
	}
	if err := req.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if s.isDeploying.Load() {
		writeJSONError(w, http.StatusConflict, "部署执行中，暂不允许修改运行时设置")
		return
	}

	s.settingsMu.Lock()
	req.ActiveEnv = s.Settings.ActiveEnv
	if req.Theme == "" {
		req.Theme = s.Settings.Theme
	}
	s.Settings = req
	toSave := s.Settings
	s.settingsMu.Unlock()

	if err := config.SaveSettings(s.workspaceDir, &toSave); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	restartRequired := strings.TrimSpace(req.ListenAddr) != "" && strings.TrimSpace(req.ListenAddr) != s.addr
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"restartRequired": restartRequired,
	})
}
