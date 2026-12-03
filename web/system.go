package web

import (
	"net/http"
)

// handlePickPath 唤起操作系统原生的文件/文件夹选择框（仅允许 POST，受全局 CSRF 同源中间件保护）
func (s *Server) handlePickPath(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.isPicking.CompareAndSwap(false, true) {
		writeJSONError(w, http.StatusConflict, "目录/文件选择窗口已打开，请先完成选择或关闭后再试")
		return
	}

	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "folder" // 默认选择文件夹
	}

	selectedPath, err := pickNativeSystemPathPlatform(r.Context(), mode, func() {
		s.isPicking.Store(false)
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if selectedPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "canceled",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"path":   selectedPath,
	})
}
