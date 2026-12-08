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
	WorkspaceRoot     string `json:"workspaceRoot"`
	DesktopNotify     bool   `json:"desktopNotify"`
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
		WorkspaceRoot:     strings.TrimSpace(st.WorkspaceRoot),
		DesktopNotify:     st.EffectiveDesktopNotify(),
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

type saveSettingsRequest struct {
	MaxWorkers      int     `json:"maxWorkers,omitempty"`
	MaxPerServer    *int    `json:"maxPerServer,omitempty"`
	ListenAddr      string  `json:"listenAddr,omitempty"`
	AutoOpenBrowser *bool   `json:"autoOpen,omitempty"`
	Theme           string  `json:"theme,omitempty"`
	WorkspaceRoot   *string `json:"workspaceRoot,omitempty"`
	DesktopNotify   *bool   `json:"desktopNotify,omitempty"`
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var rawReq saveSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&rawReq); err != nil {
		writeJSONError(w, http.StatusBadRequest, "设置 JSON 解析失败")
		return
	}
	req := config.Settings{
		MaxWorkers:      rawReq.MaxWorkers,
		MaxPerServer:    rawReq.MaxPerServer,
		ListenAddr:      rawReq.ListenAddr,
		AutoOpenBrowser: rawReq.AutoOpenBrowser,
		Theme:           rawReq.Theme,
		DesktopNotify:   rawReq.DesktopNotify,
	}
	if rawReq.WorkspaceRoot != nil {
		req.WorkspaceRoot = strings.TrimSpace(*rawReq.WorkspaceRoot)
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
	if rawReq.WorkspaceRoot == nil {
		req.WorkspaceRoot = s.settings.WorkspaceRoot
	}
	if req.DesktopNotify == nil && s.settings.DesktopNotify != nil {
		v := *s.settings.DesktopNotify
		req.DesktopNotify = &v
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
