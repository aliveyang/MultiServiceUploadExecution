package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"multi-service-deploy/config"
)

func TestRunCLI_PreflightProdGuardExecutionAndInvalidStrategy(t *testing.T) {
	wsDir := t.TempDir()
	prodPath, err := config.GetEnvPath(wsDir, "prod")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultEnvConfig("prod", "生产环境", config.EnvLevelProd)
	cfg.Variables = map[string]string{"CLI_TAG": "v2.4.0"}
	cfg.Tasks = []config.TaskConfig{
		{
			ID:       "t1",
			Name:     "local-cli-task",
			Category: config.CategoryScript,
			Steps: []config.StepConfig{
				{ID: "s1", Type: config.StepLocalCmd, Name: "输出", Command: "echo cli-${CLI_TAG}-${ENV_ID}"},
			},
		},
	}
	if err := config.SaveEnvConfig(prodPath, cfg); err != nil {
		t.Fatal(err)
	}

	// 1. 非法策略参数应直接返回退出码 2
	if code := runCLI(context.Background(), []string{"-d", wsDir, "-e", "prod", "-strategy", "invalid-mode"}); code != 2 {
		t.Fatalf("expected exit code 2 for invalid strategy, got %d", code)
	}

	// 2. -preflight 仅检查不执行，应返回退出码 0（即使未传 -yes）
	if code := runCLI(context.Background(), []string{"-d", wsDir, "-e", "prod", "-preflight"}); code != 0 {
		t.Fatalf("expected exit code 0 for preflight, got %d", code)
	}

	// 3. 生产环境实际执行缺少 -yes 应拒绝并返回退出码 2
	if code := runCLI(context.Background(), []string{"-d", wsDir, "-e", "prod"}); code != 2 {
		t.Fatalf("expected exit code 2 when prod deploy lacks -yes, got %d", code)
	}

	// 4. 生产环境传入 -yes 后成功执行并写入统一 history 目录
	if code := runCLI(context.Background(), []string{"-d", wsDir, "-e", "prod", "-yes", "-note", "cli-test"}); code != 0 {
		t.Fatalf("expected exit code 0 for prod deploy with -yes, got %d", code)
	}
	histDir := filepath.Join(wsDir, "prod", "history")
	entries, err := os.ReadDir(histDir)
	if err != nil {
		t.Fatalf("expected history dir created: %v", err)
	}
	foundJSON := false
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "run-") && strings.HasSuffix(ent.Name(), ".json") && !strings.HasSuffix(ent.Name(), ".logs.json") {
			foundJSON = true
			data, _ := os.ReadFile(filepath.Join(histDir, ent.Name()))
			if !strings.Contains(string(data), "cli-test") {
				t.Fatalf("expected archived history to contain note cli-test, got: %s", string(data))
			}
		}
	}
	if !foundJSON {
		t.Fatalf("expected archived run JSON in %s", histDir)
	}
}
