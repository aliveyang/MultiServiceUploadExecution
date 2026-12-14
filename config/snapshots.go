package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxEnvSnapshots = 10

var snapshotIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9]{3}$`)

// EnvSnapshotSummary 环境配置本地快照摘要
type EnvSnapshotSummary struct {
	ID        string `json:"id"`
	SizeBytes int64  `json:"sizeBytes"`
	CreatedAt int64  `json:"createdAt"`
}

func envSnapshotsDir(wsDir, envID string) string {
	return filepath.Join(ResolveWorkspaceDir(wsDir), ".snapshots", envID)
}

// CreateEnvSnapshot 在覆写环境主配置前，自动保存一份非密主配置快照（最多保留最近 10 份）
func CreateEnvSnapshot(wsDir, envID string) error {
	if !IsValidEnvID(envID) {
		return nil
	}
	envPath, err := GetEnvPath(wsDir, envID)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(envPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	dir := envSnapshotsDir(wsDir, envID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	snapID := strings.ReplaceAll(time.Now().Format("20060102-150405.000"), ".", "-")
	target := filepath.Join(dir, snapID+".json")
	if err := os.WriteFile(target, raw, 0644); err != nil {
		return err
	}
	pruneEnvSnapshots(dir, maxEnvSnapshots)
	return nil
}

func pruneEnvSnapshots(dir string, maxKeep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".json") {
			names = append(names, ent.Name())
		}
	}
	if len(names) <= maxKeep {
		return
	}
	sort.Slice(names, func(i, j int) bool { return names[i] > names[j] })
	for _, name := range names[maxKeep:] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// ListEnvSnapshots 列出指定环境最近的配置快照（新到旧）
func ListEnvSnapshots(wsDir, envID string) ([]EnvSnapshotSummary, error) {
	if !IsValidEnvID(envID) {
		return nil, fmt.Errorf("非法的环境标识 %q", envID)
	}
	dir := envSnapshotsDir(wsDir, envID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []EnvSnapshotSummary{}, nil
		}
		return nil, err
	}
	out := make([]EnvSnapshotSummary, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(ent.Name(), ".json")
		if !snapshotIDPattern.MatchString(id) {
			continue
		}
		var sz, mod int64
		if fi, err := ent.Info(); err == nil {
			sz = fi.Size()
			mod = fi.ModTime().UnixMilli()
		}
		out = append(out, EnvSnapshotSummary{ID: id, SizeBytes: sz, CreatedAt: mod})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// LoadEnvSnapshot 读取指定快照配置（不修改当前 secrets.json，恢复时保留现存凭据）
func LoadEnvSnapshot(wsDir, envID, snapID string) (*EnvConfig, error) {
	if !IsValidEnvID(envID) {
		return nil, fmt.Errorf("非法的环境标识 %q", envID)
	}
	if !snapshotIDPattern.MatchString(snapID) {
		return nil, fmt.Errorf("非法的快照标识 %q", snapID)
	}
	p := filepath.Join(envSnapshotsDir(wsDir, envID), snapID+".json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("读取快照文件失败: %w", err)
	}
	var cfg EnvConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析快照 JSON 失败: %w", err)
	}
	if err := ValidateAndNormalize(&cfg); err != nil {
		return nil, fmt.Errorf("快照配置校验失败: %w", err)
	}
	return &cfg, nil
}
