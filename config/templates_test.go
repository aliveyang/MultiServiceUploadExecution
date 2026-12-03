package config

import "testing"

func TestTaskTemplatesLoadSaveValidateAndWorkspaceIsolation(t *testing.T) {
	wsDir := t.TempDir()
	if err := EnsureWorkspaceDir(wsDir); err != nil {
		t.Fatalf("EnsureWorkspaceDir failed: %v", err)
	}

	// 1. 文件不存在时默认加载 4 个内置模板
	defaults, err := LoadTaskTemplates(wsDir)
	if err != nil {
		t.Fatalf("LoadTaskTemplates default failed: %v", err)
	}
	if len(defaults) != 4 {
		t.Fatalf("expected 4 default templates, got %d", len(defaults))
	}

	// 2. 修改已有模板并新增自定义模板
	defaults[0].Name = "自定义 Java 服务"
	defaults = append(defaults, TaskTemplate{
		ID:          "tpl-custom-go",
		Name:        "Go 二进制服务",
		Description: "本地交叉编译并上传启动",
		Category:    CategoryScript,
		DefaultName: "go-service",
		Steps: []StepConfig{
			{ID: "st1", Type: StepLocalCmd, Name: "编译", Command: "go build -o app ."},
			{ID: "st2", Type: StepUpload, Name: "上传", LocalPath: "app", RemotePath: "/opt/apps/go-service/", BackupRemote: true},
		},
	})
	if err := SaveTaskTemplates(wsDir, defaults); err != nil {
		t.Fatalf("SaveTaskTemplates failed: %v", err)
	}

	reloaded, err := LoadTaskTemplates(wsDir)
	if err != nil {
		t.Fatalf("LoadTaskTemplates after save failed: %v", err)
	}
	if len(reloaded) != 5 || reloaded[0].Name != "自定义 Java 服务" || reloaded[4].ID != "tpl-custom-go" {
		t.Fatalf("unexpected reloaded templates: %+v", reloaded)
	}

	// 3. templates.json 不应被 ListEnvs 识别为环境
	envs, err := ListEnvs(wsDir)
	if err != nil {
		t.Fatalf("ListEnvs failed: %v", err)
	}
	for _, e := range envs {
		if e.ID == "templates" {
			t.Fatal("templates.json must not be listed as an environment")
		}
	}

	// 4. 高危远端路径在模板校验中必须被拦截
	bad := []TaskTemplate{
		{
			ID:       "tpl-bad",
			Name:     "高危模板",
			Category: CategoryScript,
			Steps: []StepConfig{
				{ID: "st1", Type: StepUpload, LocalPath: "dist", RemotePath: "/etc", CleanRemote: true},
			},
		},
	}
	if err := SaveTaskTemplates(wsDir, bad); err == nil {
		t.Fatal("expected dangerous remote path in template to be rejected")
	}
}
