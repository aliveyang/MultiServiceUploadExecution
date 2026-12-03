package config

import (
	"testing"
)

func TestWorkspaceLifecycleAndSettings(t *testing.T) {
	wsDir := t.TempDir()

	if err := EnsureWorkspaceDir(wsDir); err != nil {
		t.Fatalf("EnsureWorkspaceDir failed: %v", err)
	}

	envs, err := ListEnvs(wsDir)
	if err != nil {
		t.Fatalf("ListEnvs failed: %v", err)
	}
	if len(envs) != 1 || envs[0].ID != DefaultEnvID {
		t.Fatalf("expected 1 default env, got %+v", envs)
	}

	if IsValidEnvID("settings") || IsValidEnvID("templates") || IsValidEnvID("../prod") || IsValidEnvID("") {
		t.Fatal("expected reserved or traversal env IDs to be rejected")
	}
	if !IsValidEnvID("prod-01") || !IsValidEnvID("dev_local") {
		t.Fatal("expected valid env IDs to pass")
	}

	// 给 default 添加服务器和任务后克隆
	defPath, _ := GetEnvPath(wsDir, DefaultEnvID)
	defCfg, _ := LoadRawEnvConfig(defPath)
	defCfg.Servers = []ServerConfig{{ID: "s1", Name: "测试机", Host: "10.0.0.2", Username: "root", Password: "abc"}}
	defCfg.Tasks = []TaskConfig{{ID: "t1", Name: "demo-app", ServerIDs: []string{"s1"}, Steps: []StepConfig{{ID: "st1", Type: StepLocalCmd, Command: "echo ok"}}}}
	if err := SaveEnvConfig(defPath, defCfg); err != nil {
		t.Fatalf("SaveEnvConfig failed: %v", err)
	}

	// 克隆且清空服务器列表
	prodCfg, err := CreateEnv(wsDir, "prod", "生产环境", EnvLevelProd, DefaultEnvID, true)
	if err != nil {
		t.Fatalf("CreateEnv clone failed: %v", err)
	}
	if prodCfg.Meta.Level != EnvLevelProd || len(prodCfg.Servers) != 0 || len(prodCfg.Tasks) != 1 || len(prodCfg.Tasks[0].ServerIDs) != 0 {
		t.Fatalf("unexpected cloned prod env: %+v", prodCfg)
	}

	// 删除 default 后仅剩 prod，再删 prod 应被禁止
	if err := DeleteEnv(wsDir, DefaultEnvID); err != nil {
		t.Fatalf("DeleteEnv default failed: %v", err)
	}
	if err := DeleteEnv(wsDir, "prod"); err == nil {
		t.Fatal("expected deleting last env to be rejected")
	}

	// Settings 读写与校验
	autoOpen := false
	st := &Settings{
		MaxWorkers:      8,
		ListenAddr:      "127.0.0.1:9090",
		AutoOpenBrowser: &autoOpen,
		ActiveEnv:       "prod",
		Theme:           "dark",
	}
	if err := SaveSettings(wsDir, st); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}
	loaded, err := LoadSettings(wsDir)
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if loaded.MaxWorkers != 8 || loaded.ActiveEnv != "prod" || loaded.Theme != "dark" || *loaded.AutoOpenBrowser {
		t.Fatalf("unexpected loaded settings: %+v", loaded)
	}
	if err := (&Settings{MaxWorkers: 300}).Validate(); err == nil {
		t.Fatal("expected invalid maxWorkers=300 to fail")
	}
}
