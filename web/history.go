package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/deployer"
	"multi-service-deploy/logger"
)

const (
	maxStepLogsPerNode      = 2000
	maxHistoryRecordsPerEnv = 100
)

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func appendCappedLogs(list []deployer.StepLogPayload, item deployer.StepLogPayload, limit int) []deployer.StepLogPayload {
	if limit <= 0 {
		return append(list, item)
	}
	if len(list) >= limit {
		keep := limit - 1
		copy(list, list[len(list)-keep:])
		list[keep] = item
		return list[:limit]
	}
	return append(list, item)
}

func historyDir(wsDir, envID string) string {
	return filepath.Join(wsDir, envID, "history")
}

func runFilePath(wsDir, envID, runID, suffix string) string {
	return filepath.Join(historyDir(wsDir, envID), "run-"+runID+suffix)
}

type historyStore struct {
	wsDir string
}

type runCollector struct {
	wsDir string
	scope string
	logMu sync.Mutex
	rec   *deployer.RunRecord
	logs  map[string][]deployer.StepLogPayload
	done  bool
}

func newHistoryStore(wsDir string) *historyStore {
	return &historyStore{wsDir: wsDir}
}

func (h *historyStore) begin(envID, runID string) *runCollector {
	c := &runCollector{
		wsDir: h.wsDir,
		scope: envID,
		logs:  make(map[string][]deployer.StepLogPayload),
	}
	if !config.IsValidEnvID(envID) || !runIDPattern.MatchString(runID) {
		c.scope = ""
		return c
	}
	return c
}

func (h *historyStore) end(c *runCollector) {
	if c != nil {
		c.finalize()
	}
}

func (c *runCollector) observe(ev deployer.RunEvent) {
	switch ev.Type {
	case deployer.EventRunStarted, deployer.EventRunFinished:
		if rec, ok := ev.Payload.(*deployer.RunRecord); ok && rec != nil {
			cp := rec.Clone()
			c.logMu.Lock()
			c.rec = cp
			c.logMu.Unlock()
		}
	case deployer.EventStepLog:
		if p, ok := ev.Payload.(deployer.StepLogPayload); ok {
			c.logMu.Lock()
			c.logs[p.NodeKey] = appendCappedLogs(c.logs[p.NodeKey], p, maxStepLogsPerNode)
			c.logMu.Unlock()
		}
	}
}

func (c *runCollector) finalize() {
	c.logMu.Lock()
	need := c.rec != nil && !c.done
	c.logMu.Unlock()
	if need {
		c.persist()
	}
}

func writeHistoryFileAtomic(dir, targetPath string, data []byte) error {
	tmpFile, err := os.CreateTemp(dir, ".hist-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (c *runCollector) persist() {
	if c.wsDir == "" || c.scope == "" {
		return
	}
	c.logMu.Lock()
	if c.rec == nil || c.done {
		c.logMu.Unlock()
		return
	}
	recCopy := *c.rec.Clone()
	if recCopy.Status == deployer.StatusRunning {
		recCopy.Status = deployer.StatusFailed
	}
	if recCopy.End.IsZero() {
		recCopy.End = time.Now()
	}
	if recCopy.DurationMs <= 0 {
		recCopy.DurationMs = recCopy.End.Sub(recCopy.Start).Milliseconds()
	}
	logsCopy := make(map[string][]deployer.StepLogPayload, len(c.logs))
	for k, v := range c.logs {
		logsCopy[k] = append([]deployer.StepLogPayload(nil), v...)
	}
	c.done = true
	c.logMu.Unlock()

	// 在锁外执行原子文件写入与日志输出，防止与 OnLog 回调锁形成死锁
	dir := historyDir(c.wsDir, c.scope)
	if err := os.MkdirAll(dir, 0755); err != nil {
		logger.Error("创建历史归档目录失败: %v", err)
		return
	}
	if data, err := json.MarshalIndent(&recCopy, "", "  "); err == nil {
		if err := writeHistoryFileAtomic(dir, runFilePath(c.wsDir, c.scope, recCopy.ID, ".json"), data); err != nil {
			logger.Error("写入发布记录失败: %v", err)
		}
	}
	if logData, err := json.Marshal(logsCopy); err == nil {
		if err := writeHistoryFileAtomic(dir, runFilePath(c.wsDir, c.scope, recCopy.ID, ".logs.json"), logData); err != nil {
			logger.Error("写入节点日志归档失败: %v", err)
		}
	}
	pruneOldHistory(dir, maxHistoryRecordsPerEnv)
}

func pruneOldHistory(dir string, maxKeep int) {
	if maxKeep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, "run-") || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".logs.json") {
			continue
		}
		names = append(names, name)
	}
	if len(names) <= maxKeep {
		return
	}
	sort.Slice(names, func(i, j int) bool {
		return names[i] > names[j]
	})
	for _, name := range names[maxKeep:] {
		_ = os.Remove(filepath.Join(dir, name))
		logName := strings.TrimSuffix(name, ".json") + ".logs.json"
		_ = os.Remove(filepath.Join(dir, logName))
	}
}

type runSummary struct {
	ID           string   `json:"id"`
	EnvID        string   `json:"envId"`
	EnvName      string   `json:"envName"`
	Status       string   `json:"status"`
	Start        string   `json:"start"`
	End          string   `json:"end"`
	DurationMs   int64    `json:"durationMs"`
	TotalNodes   int      `json:"totalNodes"`
	SuccessNodes int      `json:"successNodes"`
	FailedNodes  int      `json:"failedNodes"`
	TaskNames    []string `json:"taskNames,omitempty"`
}

func (s *Server) handleHistoryList(w http.ResponseWriter, r *http.Request) {
	_, envID := s.resolveEnvPath(r)
	limit := 30
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	records, err := loadRunRecords(s.workspaceDir, envID, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	list := make([]runSummary, 0, len(records))
	for _, rec := range records {
		seen := make(map[string]bool)
		tasks := make([]string, 0)
		for _, n := range rec.Nodes {
			if n.TaskName != "" && !seen[n.TaskName] {
				seen[n.TaskName] = true
				tasks = append(tasks, n.TaskName)
			}
		}
		list = append(list, runSummary{
			ID:           rec.ID,
			EnvID:        rec.EnvID,
			EnvName:      rec.EnvName,
			Status:       rec.Status,
			Start:        rec.Start.Format(time.RFC3339),
			End:          rec.End.Format(time.RFC3339),
			DurationMs:   rec.DurationMs,
			TotalNodes:   rec.TotalNodes,
			SuccessNodes: rec.SuccessNodes,
			FailedNodes:  rec.FailedNodes,
			TaskNames:    tasks,
		})
		if len(list) >= limit {
			break
		}
	}

	w.Header().Set("X-Env-ID", envID)
	writeJSON(w, http.StatusOK, map[string]any{"history": list})
}

func (s *Server) handleHistoryDetail(w http.ResponseWriter, r *http.Request) {
	_, envID := s.resolveEnvPath(r)
	runID := strings.TrimSpace(r.PathValue("id"))
	if !runIDPattern.MatchString(runID) {
		writeJSONError(w, http.StatusBadRequest, "无效的发布记录编号")
		return
	}
	rec, logs, err := loadRunDetail(s.workspaceDir, envID, runID)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSONError(w, http.StatusNotFound, "未找到该发布记录")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("X-Env-ID", envID)
	writeJSON(w, http.StatusOK, map[string]any{
		"run":  rec,
		"logs": logs,
	})
}

func loadRunRecords(wsDir, envID string, limit int) ([]deployer.RunRecord, error) {
	dir := historyDir(wsDir, envID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []deployer.RunRecord{}, nil
		}
		return nil, fmt.Errorf("读取历史目录失败: %w", err)
	}

	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, "run-") || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".logs.json") {
			continue
		}
		names = append(names, name)
	}
	// run-YYYYMMDD-HHMMSS-mmm.json 按字典序倒序天然接近时间降序，避免全量读盘反序列化
	sort.Slice(names, func(i, j int) bool {
		return names[i] > names[j]
	})
	maxRead := limit + 5
	if limit <= 0 || maxRead > len(names) {
		maxRead = len(names)
	}

	records := make([]deployer.RunRecord, 0, maxRead)
	for _, name := range names[:maxRead] {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var rec deployer.RunRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].Start.Equal(records[j].Start) {
			return records[i].Start.After(records[j].Start)
		}
		return records[i].ID > records[j].ID
	})
	if limit > 0 && len(records) > limit {
		records = records[:limit]
	}
	return records, nil
}

func loadRunDetail(wsDir, envID, runID string) (*deployer.RunRecord, map[string][]deployer.StepLogPayload, error) {
	if !config.IsValidEnvID(envID) || !runIDPattern.MatchString(runID) {
		return nil, nil, fmt.Errorf("无效的环境或发布记录编号")
	}
	data, err := os.ReadFile(runFilePath(wsDir, envID, runID, ".json"))
	if err != nil {
		return nil, nil, err
	}
	var rec deployer.RunRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, nil, err
	}
	logs := make(map[string][]deployer.StepLogPayload)
	if logData, err := os.ReadFile(runFilePath(wsDir, envID, runID, ".logs.json")); err == nil {
		_ = json.Unmarshal(logData, &logs)
	}
	return &rec, logs, nil
}
