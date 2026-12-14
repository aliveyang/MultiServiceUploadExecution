package config

import (
	"path/filepath"
	"testing"
	"time"
)

func TestEnvSnapshotsCreateListAndLoad(t *testing.T) {
	wsDir := t.TempDir()
	envPath := filepath.Join(wsDir, "dev.json")

	cfg := DefaultEnvConfig("dev", "开发环境", EnvLevelDev)
	cfg.Meta.Description = "v1"
	if err := SaveEnvConfig(envPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := CreateEnvSnapshot(wsDir, "dev"); err != nil {
		t.Fatalf("CreateEnvSnapshot 1 失败: %v", err)
	}
	time.Sleep(15 * time.Millisecond)

	cfg.Meta.Description = "v2"
	if err := SaveEnvConfig(envPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := CreateEnvSnapshot(wsDir, "dev"); err != nil {
		t.Fatalf("CreateEnvSnapshot 2 失败: %v", err)
	}

	list, err := ListEnvSnapshots(wsDir, "dev")
	if err != nil {
		t.Fatalf("ListEnvSnapshots 失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("期望 2 份快照，实际 %d", len(list))
	}

	// 最新快照应为 v2，最旧为 v1
	loadedOld, err := LoadEnvSnapshot(wsDir, "dev", list[1].ID)
	if err != nil {
		t.Fatalf("LoadEnvSnapshot 失败: %v", err)
	}
	if loadedOld.Meta.Description != "v1" {
		t.Fatalf("期望读取到 v1 快照，实际 %q", loadedOld.Meta.Description)
	}
}
