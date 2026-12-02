package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

var keyNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

const maxKeyBytes = 64 * 1024

func keysDir(wsDir, envID string) string {
	return filepath.Join(wsDir, envID, "keys")
}

type keyInfo struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Algorithm   string   `json:"algorithm"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	SizeBytes   int64    `json:"sizeBytes"`
	ModifiedAt  int64    `json:"modifiedAt"`
	Encrypted   bool     `json:"encrypted,omitempty"`
	UsedBy      []string `json:"usedBy,omitempty"`
}

func (s *Server) handleKeys(w http.ResponseWriter, r *http.Request) {
	_, envID := s.resolveEnvPath(r)
	switch r.Method {
	case http.MethodGet:
		s.listKeys(w, envID)
	case http.MethodPost:
		s.importKey(w, r, envID)
	case http.MethodDelete:
		s.deleteKey(w, r, envID)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) listKeys(w http.ResponseWriter, envID string) {
	dir := keysDir(s.workspaceDir, envID)
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("读取密钥目录失败: %v", err))
		return
	}

	usedBy := s.keyReferences(envID)
	list := make([]keyInfo, 0)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		name := entry.Name()
		if !keyNamePattern.MatchString(name) {
			continue
		}
		info, err := buildKeyInfo(dir, name)
		if err != nil {
			continue
		}
		info.UsedBy = usedBy[name]
		list = append(list, info)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

	w.Header().Set("X-Env-ID", envID)
	writeJSON(w, http.StatusOK, map[string]any{"keys": list, "dir": dir})
}

func buildKeyInfo(dir, name string) (keyInfo, error) {
	p := filepath.Join(dir, name)
	fi, err := os.Stat(p)
	if err != nil {
		return keyInfo{}, err
	}
	if fi.Size() > maxKeyBytes {
		return keyInfo{}, fmt.Errorf("私钥文件体积超出限制 (%d > %d)", fi.Size(), maxKeyBytes)
	}
	content, err := os.ReadFile(p)
	if err != nil {
		return keyInfo{}, err
	}
	info := keyInfo{
		Name:       name,
		Path:       filepath.ToSlash(p),
		Algorithm:  "unknown",
		SizeBytes:  fi.Size(),
		ModifiedAt: fi.ModTime().UnixMilli(),
	}
	algo, fp, err := deployer.PrivateKeyMeta(content, "")
	if err == nil {
		info.Algorithm = algo
		info.Fingerprint = fp
		info.Encrypted = fp == ""
	}
	return info, nil
}

func (s *Server) keyReferences(envID string) map[string][]string {
	refs := make(map[string][]string)
	p, err := config.GetEnvPath(s.workspaceDir, envID)
	if err != nil {
		return refs
	}
	cfg, err := config.LoadRawEnvConfig(p)
	if err != nil || cfg == nil {
		return refs
	}
	for _, srv := range cfg.Servers {
		kp := strings.TrimSpace(srv.PrivateKeyPath)
		if kp == "" {
			continue
		}
		base := filepath.Base(filepath.FromSlash(kp))
		refs[base] = append(refs[base], srv.Name)
	}
	return refs
}

func (s *Server) importKey(w http.ResponseWriter, r *http.Request, envID string) {
	var req struct {
		Name       string `json:"name"`
		Content    string `json:"content"`
		Path       string `json:"path,omitempty"`
		Passphrase string `json:"passphrase,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	var content []byte
	var sourceName string
	if trimmedPath := strings.TrimSpace(req.Path); trimmedPath != "" {
		if req.Content != "" {
			writeJSONError(w, http.StatusBadRequest, "请勿同时传入 content 与 path")
			return
		}
		cleanPath := filepath.Clean(trimmedPath)
		fi, err := os.Stat(cleanPath)
		if err != nil || fi.IsDir() {
			writeJSONError(w, http.StatusBadRequest, "指定的私钥文件不存在或为目录")
			return
		}
		data, err := os.ReadFile(cleanPath)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("读取私钥文件失败: %v", err))
			return
		}
		content = data
		sourceName = filepath.Base(cleanPath)
	} else {
		content = []byte(req.Content)
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = sourceName
	}
	if !keyNamePattern.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "密钥文件名非法（仅允许字母数字开头，含字母/数字/点/下划线/短横线）")
		return
	}
	if len(content) == 0 || len(content) > maxKeyBytes {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("私钥长度需在 1 ~ %d 字节之间", maxKeyBytes))
		return
	}

	algo, fp, err := deployer.PrivateKeyMeta(content, req.Passphrase)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("无效的 SSH 私钥: %v", err))
		return
	}

	dir := keysDir(s.workspaceDir, envID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("创建密钥目录失败: %v", err))
		return
	}

	dst := filepath.Join(dir, name)
	if _, err := os.Stat(dst); err == nil {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("密钥 %q 已存在", name))
		return
	}
	if err := os.WriteFile(dst, content, 0600); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("保存私钥失败: %v", err))
		return
	}

	logger.System("已导入 SSH 私钥 %q 到环境 [%s]", name, envID)
	writeJSON(w, http.StatusOK, keyInfo{
		Name:        name,
		Path:        filepath.ToSlash(dst),
		Algorithm:   algo,
		Fingerprint: fp,
		SizeBytes:   int64(len(content)),
		ModifiedAt:  time.Now().UnixMilli(),
		Encrypted:   fp == "",
	})
}

func (s *Server) deleteKey(w http.ResponseWriter, r *http.Request, envID string) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if !keyNamePattern.MatchString(id) {
		writeJSONError(w, http.StatusBadRequest, "无效的密钥文件名")
		return
	}
	p := filepath.Join(keysDir(s.workspaceDir, envID), id)
	if _, err := os.Stat(p); err != nil {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf("密钥 %q 不存在", id))
		return
	}
	if err := os.Remove(p); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("删除密钥失败: %v", err))
		return
	}
	logger.System("已从环境 [%s] 删除私钥 %q", envID, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
