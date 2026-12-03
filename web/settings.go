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
	MaxPerServer      int    `json:"maxPerServer"`
	ListenAddr        string `json:"listenAddr"`
	ListenAddrSetting string `json:"listenAddrSetting"`
	ListenAddrRestart bool   `json:"listenAddrRestart"`
	AutoOpenBrowser   bool   `json:"autoOpenBrowser"`
	ListenAddrDefault string `json:"listenAddrDefault"`
	Theme             string `json:"theme"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	s.writeSettingsView(w)
}

func (s *Server) currentSettings() config.Settings {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.settings
}

func (s *Server) persistActiveEnv(envID string) {
	s.settingsMu.Lock()
	s.settings.ActiveEnv = envID
	st := s.settings
	s.settingsMu.Unlock()
	if err := config.SaveSettings(s.workspaceDir, &st); err != nil {
		logger.Error("保存活动环境失败: %v", err)
	}
}

func needsRestart(listenAddrSetting, activeAddr string) bool {
	effective := strings.TrimSpace(listenAddrSetting)
	if effective == "" {
		effective = config.DefaultListenAddr
	}
	return effective != activeAddr
}

func (s *Server) writeSettingsView(w http.ResponseWriter) {
	st := s.currentSettings()
	view := settingsView{
		MaxWorkers:        st.MaxWorkers,
		MaxPerServer:      st.EffectiveMaxPerServer(),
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
	view.ListenAddrRestart = needsRestart(view.ListenAddrSetting, s.addr)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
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
	req.ActiveEnv = s.settings.ActiveEnv
	if req.MaxPerServer == nil && s.settings.MaxPerServer != nil {
		v := *s.settings.MaxPerServer
		req.MaxPerServer = &v
	}
	if req.Theme == "" {
		req.Theme = s.settings.Theme
	}
	toSave := req
	if err := config.SaveSettings(s.workspaceDir, &toSave); err != nil {
		s.settingsMu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.settings = toSave
	s.settingsMu.Unlock()

	restartRequired := needsRestart(toSave.ListenAddr, s.addr)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"restartRequired": restartRequired,
	})
}
