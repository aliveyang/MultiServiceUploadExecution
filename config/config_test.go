package config

import (
	"path/filepath"
	"testing"
)

func TestValidateAndNormalizeAllowsEmptyEnv(t *testing.T) {
	cfg := DefaultEnvConfig("test", "测试环境", EnvLevelTest)
	if err := ValidateAndNormalize(cfg); err != nil {
		t.Fatalf("expected empty env to be valid, got error: %v", err)
	}
	if cfg.Version != CurrentConfigVersion {
		t.Fatalf("expected version %d, got %d", CurrentConfigVersion, cfg.Version)
	}
}

func TestIsDangerousRemotePath(t *testing.T) {
	dangerous := []string{
		"", " ", "/", "/*", "/root", "/root/", "/etc", "/bin", "/usr", "/home",
		"/var", "/opt", ".", "..", "../etc", "a/../../etc", `\etc`,
	}
	for _, p := range dangerous {
		if !IsDangerousRemotePath(p) {
			t.Errorf("expected %q to be dangerous", p)
		}
	}

	safe := []string{"/opt/apps/demo", "/var/www/demo-web", "/home/deploy/services", "app/dist"}
	for _, p := range safe {
		if IsDangerousRemotePath(p) {
			t.Errorf("expected %q to be safe", p)
		}
	}
}

func TestValidateBlocksDangerousUploadCleanOrBackup(t *testing.T) {
	cfg := DefaultEnvConfig("prod", "生产", EnvLevelProd)
	cfg.Tasks = []TaskConfig{
		{
			ID:   "t1",
			Name: "web",
			Steps: []StepConfig{
				{ID: "s1", Type: StepUpload, LocalPath: "dist", RemotePath: "/etc", BackupRemote: true},
			},
		},
	}
	if err := ValidateAndNormalize(cfg); err == nil {
		t.Fatal("expected dangerous path /etc with BackupRemote=true to be rejected")
	}

	cfg.Tasks[0].Steps[0].BackupRemote = false
	cfg.Tasks[0].Steps[0].CleanRemote = true
	cfg.Tasks[0].Steps[0].RemotePath = "../../root"
	if err := ValidateAndNormalize(cfg); err == nil {
		t.Fatal("expected dangerous escape path ../../root with CleanRemote=true to be rejected")
	}
}

func TestMaskMergeExportAndExpandEnv(t *testing.T) {
	t.Setenv("TEST_SSH_PASS", "real-secret-from-env")
	t.Setenv("TEST_KEY_PATH", "/tmp/id_ed25519")

	orig := DefaultEnvConfig("test", "测试", EnvLevelTest)
	orig.Servers = []ServerConfig{
		{
			ID:             "srv-1",
			Name:           "测试机1",
			Host:           "192.168.1.10",
			Port:           22,
			Username:       "root",
			AuthType:       "password",
			Password:       "${TEST_SSH_PASS}",
			PrivateKeyPath: "${TEST_KEY_PATH}",
			Passphrase:     "pp-123",
		},
	}

	masked := MaskConfig(orig)
	if masked.Servers[0].Password != SecretMask || masked.Servers[0].Passphrase != SecretMask {
		t.Fatalf("expected secrets to be masked, got pass=%q pp=%q", masked.Servers[0].Password, masked.Servers[0].Passphrase)
	}
	if orig.Servers[0].Password != "${TEST_SSH_PASS}" {
		t.Fatal("MaskConfig mutated original config")
	}

	// 回传掩码时保留原值（含 ${ENV}）；未匹配原记录的掩码必须清空防字面 ****** 落盘
	masked.Servers[0].Note = "updated"
	masked.Servers = append(masked.Servers, ServerConfig{ID: "srv-new", Host: "10.0.0.99", Username: "root", Password: SecretMask, Passphrase: SecretMask})
	merged := MergePreservingSecrets(orig, masked)
	if merged.Servers[0].Password != "${TEST_SSH_PASS}" || merged.Servers[0].Passphrase != "pp-123" {
		t.Fatalf("expected secrets to be preserved, got pass=%q pp=%q", merged.Servers[0].Password, merged.Servers[0].Passphrase)
	}
	if merged.Servers[1].Password != "" || merged.Servers[1].Passphrase != "" {
		t.Fatalf("expected unmatched server mask to be cleared, got pass=%q pp=%q", merged.Servers[1].Password, merged.Servers[1].Passphrase)
	}

	// 导出配置必须彻底剥离密码/口令
	exported := SanitizeForExport(orig)
	if exported.Servers[0].Password != "" || exported.Servers[0].Passphrase != "" {
		t.Fatalf("expected exported config secrets to be cleared, got pass=%q pp=%q", exported.Servers[0].Password, exported.Servers[0].Passphrase)
	}

	// 环境变量展开
	expanded := ExpandEnvVariables(orig)
	if expanded.Servers[0].Password != "real-secret-from-env" || expanded.Servers[0].PrivateKeyPath != "/tmp/id_ed25519" {
		t.Fatalf("unexpected expanded values: pass=%q key=%q", expanded.Servers[0].Password, expanded.Servers[0].PrivateKeyPath)
	}
}

func TestSaveAndLoadRawEnvConfig(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "test.json")

	cfg := DefaultEnvConfig("test", "测试环境", EnvLevelTest)
	cfg.Servers = []ServerConfig{
		{ID: "s1", Name: "应用机", Host: "10.0.0.1", Username: "app", Password: "pwd"},
	}
	cfg.Tasks = []TaskConfig{
		{
			ID:        "t1",
			Name:      "demo-app",
			Category:  CategoryJava,
			WorkDir:   `D:\projects\demo\demo-app`,
			ServerIDs: []string{"s1"},
			Steps: []StepConfig{
				{ID: "st1", Type: StepLocalCmd, Command: "mvn clean package -DskipTests"},
				{ID: "st2", Type: StepUpload, LocalPath: "target/*.jar", RemotePath: "/opt/apps/demo/", BackupRemote: true},
				{ID: "st3", Type: StepHealthCheck, CheckMode: "tcp", CheckPort: 8080},
			},
		},
	}

	if err := SaveEnvConfig(filePath, cfg); err != nil {
		t.Fatalf("SaveEnvConfig failed: %v", err)
	}

	loaded, err := LoadRawEnvConfig(filePath)
	if err != nil {
		t.Fatalf("LoadRawEnvConfig failed: %v", err)
	}
	if len(loaded.Tasks) != 1 || len(loaded.Tasks[0].Steps) != 3 {
		t.Fatalf("unexpected loaded tasks/steps: %+v", loaded.Tasks)
	}
	if loaded.Servers[0].Port != 22 || loaded.Tasks[0].Steps[2].TimeoutSec != 60 {
		t.Fatalf("expected default port 22 and timeout 60, got port=%d timeout=%d", loaded.Servers[0].Port, loaded.Tasks[0].Steps[2].TimeoutSec)
	}
}

func TestExpandEnvPreservesLiteralDollarsAndMasksWhitespace(t *testing.T) {
	t.Setenv("TEST_PP_VAL", "ok-pp")
	cfg := DefaultEnvConfig("test", "测试", EnvLevelTest)
	cfg.Servers = []ServerConfig{
		{
			ID:         "s1",
			Host:       "10.0.0.1",
			Username:   "root",
			Password:   "p@ss$123$$end",
			Passphrase: "${TEST_PP_VAL}",
		},
		{
			ID:         "s2",
			Host:       "10.0.0.2",
			Username:   "root",
			Password:   "   ",
			Passphrase: "\t",
		},
	}

	expanded := ExpandEnvVariables(cfg)
	if expanded.Servers[0].Password != "p@ss$123$$end" {
		t.Fatalf("expected literal $ in password preserved, got %q", expanded.Servers[0].Password)
	}
	if expanded.Servers[0].Passphrase != "ok-pp" {
		t.Fatalf("expected ${TEST_PP_VAL} expanded, got %q", expanded.Servers[0].Passphrase)
	}

	masked := MaskConfig(cfg)
	if masked.Servers[1].Password != SecretMask || masked.Servers[1].Passphrase != SecretMask {
		t.Fatalf("expected whitespace secrets masked, got pass=%q pp=%q", masked.Servers[1].Password, masked.Servers[1].Passphrase)
	}
}

func TestCloneEnvConfigDeepCopyIndependence(t *testing.T) {
	en := true
	ro := false
	orig := &EnvConfig{
		Version: CurrentConfigVersion,
		Meta:    EnvMeta{Name: "orig", Level: EnvLevelTest},
		Servers: []ServerConfig{{ID: "s1", Host: "10.0.0.1", Username: "root"}},
		Tasks: []TaskConfig{{
			ID:        "t1",
			Name:      "app",
			ServerIDs: []string{"s1"},
			Steps: []StepConfig{{
				ID:      "st1",
				Type:    StepLocalCmd,
				Enabled: &en,
				RunOnce: &ro,
				Exclude: []string{".git"},
			}},
		}},
		Presets: []PresetConfig{{
			ID:     "p1",
			Name:   "全量",
			Stages: []PresetStage{{Name: "第1批", TaskIDs: []string{"t1"}}},
		}},
	}

	cp := cloneEnvConfig(orig)
	cp.Servers[0].Host = "10.0.0.99"
	cp.Tasks[0].ServerIDs[0] = "s2"
	*cp.Tasks[0].Steps[0].Enabled = false
	*cp.Tasks[0].Steps[0].RunOnce = true
	cp.Tasks[0].Steps[0].Exclude[0] = "node_modules"
	cp.Presets[0].Stages[0].TaskIDs[0] = "t2"

	if orig.Servers[0].Host != "10.0.0.1" || orig.Tasks[0].ServerIDs[0] != "s1" ||
		!*orig.Tasks[0].Steps[0].Enabled || *orig.Tasks[0].Steps[0].RunOnce ||
		orig.Tasks[0].Steps[0].Exclude[0] != ".git" || orig.Presets[0].Stages[0].TaskIDs[0] != "t1" {
		t.Fatalf("mutating cloned config leaked into original: %+v", orig)
	}
}

func TestSettingsLoopbackAndMaxPerServerAndLoadProfile(t *testing.T) {
	wsDir := t.TempDir()

	// 1. 默认 MaxPerServer 为 1，显式设 0 可持久化并加载
	st, err := LoadSettings(wsDir)
	if err != nil {
		t.Fatalf("LoadSettings default failed: %v", err)
	}
	if st.EffectiveMaxPerServer() != 1 {
		t.Fatalf("expected default EffectiveMaxPerServer=1, got %d", st.EffectiveMaxPerServer())
	}

	zero := 0
	if err := SaveSettings(wsDir, &Settings{MaxWorkers: 10, MaxPerServer: &zero, ListenAddr: "127.0.0.1:8080"}); err != nil {
		t.Fatalf("SaveSettings with maxPerServer=0 failed: %v", err)
	}
	loaded, err := LoadSettings(wsDir)
	if err != nil {
		t.Fatalf("LoadSettings reload failed: %v", err)
	}
	if loaded.EffectiveMaxPerServer() != 0 {
		t.Fatalf("expected reloaded EffectiveMaxPerServer=0, got %d", loaded.EffectiveMaxPerServer())
	}

	badMps := -1
	if err := (&Settings{MaxPerServer: &badMps}).Validate(); err == nil {
		t.Fatal("expected maxPerServer=-1 to be rejected")
	}
	overMps := 51
	if err := (&Settings{MaxPerServer: &overMps}).Validate(); err == nil {
		t.Fatal("expected maxPerServer=51 to be rejected")
	}

	// 2. ListenAddr 必须严格为本地回环地址（含磁盘直读兜底校验）
	for _, validAddr := range []string{"", "127.0.0.1:8080", "localhost:9090", "[::1]:8080"} {
		if err := (&Settings{ListenAddr: validAddr}).Validate(); err != nil {
			t.Errorf("expected loopback listenAddr %q to be valid, got %v", validAddr, err)
		}
	}
	for _, invalidAddr := range []string{"0.0.0.0:8080", "192.168.1.10:8080", "[::]:8080", "example.com:8080"} {
		if err := (&Settings{ListenAddr: invalidAddr}).Validate(); err == nil {
			t.Errorf("expected non-loopback listenAddr %q to be rejected", invalidAddr)
		}
	}
	if err := writeJSONAtomic(SettingsPath(wsDir), ".settings-bad-*.tmp", &Settings{MaxWorkers: 5, ListenAddr: "0.0.0.0:8080"}); err != nil {
		t.Fatal(err)
	}
	diskLoaded, err := LoadSettings(wsDir)
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if diskLoaded.ListenAddr != "" {
		t.Fatalf("expected non-loopback ListenAddr from disk to be ignored, got %q", diskLoaded.ListenAddr)
	}

	// 3. StepConfig.IsLoadProfile 默认 true，设置 false 后深拷贝独立
	lp := false
	step := StepConfig{ID: "s1", Type: StepRemoteCmd, LoadProfile: &lp}
	if (&StepConfig{Type: StepRemoteCmd}).IsLoadProfile() != true {
		t.Fatal("expected nil LoadProfile to default to true")
	}
	if step.IsLoadProfile() != false {
		t.Fatal("expected explicit LoadProfile=false")
	}
	origCfg := &EnvConfig{
		Version: CurrentConfigVersion,
		Meta:    EnvMeta{Name: "t", Level: EnvLevelTest},
		Tasks:   []TaskConfig{{ID: "t1", Name: "t1", Steps: []StepConfig{step}}},
	}
	cp := cloneEnvConfig(origCfg)
	*cp.Tasks[0].Steps[0].LoadProfile = true
	if origCfg.Tasks[0].Steps[0].IsLoadProfile() {
		t.Fatal("mutating cloned LoadProfile leaked into original")
	}
}

func TestJumpServerValidationAndResolution(t *testing.T) {
	t.Setenv("JUMP_PWD", "jump-secret")

	// 自指应失败
	selfCfg := DefaultEnvConfig("test", "t", EnvLevelTest)
	selfCfg.Servers = []ServerConfig{{ID: "s1", Host: "10.0.0.1", Username: "root", JumpServerID: "s1"}}
	if err := ValidateAndNormalize(selfCfg); err == nil {
		t.Fatal("expected self-referencing jump server to fail")
	}

	// 循环引用应失败
	cycleCfg := DefaultEnvConfig("test", "t", EnvLevelTest)
	cycleCfg.Servers = []ServerConfig{
		{ID: "s1", Host: "10.0.0.1", Username: "root", JumpServerID: "s2"},
		{ID: "s2", Host: "10.0.0.2", Username: "root", JumpServerID: "s1"},
	}
	if err := ValidateAndNormalize(cycleCfg); err == nil {
		t.Fatal("expected cyclic jump server chain to fail")
	}

	// 正常多跳链路展开及独立性
	validCfg := DefaultEnvConfig("test", "t", EnvLevelTest)
	validCfg.Servers = []ServerConfig{
		{ID: "bastion", Name: "跳板机", Host: "1.2.3.4", Username: "ops", Password: "${JUMP_PWD}"},
		{ID: "app", Name: "应用机", Host: "10.0.1.10", Username: "app", Password: "pwd", JumpServerID: "bastion"},
	}
	if err := ValidateAndNormalize(validCfg); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	expanded := ExpandEnvVariables(validCfg)
	if expanded.Servers[1].JumpServer == nil || expanded.Servers[1].JumpServer.ID != "bastion" {
		t.Fatalf("expected app server JumpServer to be resolved, got %+v", expanded.Servers[1].JumpServer)
	}
	if expanded.Servers[1].JumpServer.Password != "jump-secret" {
		t.Fatalf("expected jump server env var expanded, got %q", expanded.Servers[1].JumpServer.Password)
	}
}

func TestRenderTemplateAndResolveWorkDirAndSettings(t *testing.T) {
	vars := BuildStepVars(
		"prod", "生产环境", EnvLevelProd,
		map[string]string{"APP_ROOT": "/opt/prod", "PROFILE": "prod"},
		TaskConfig{ID: "t1", Name: "api-svc"},
		&ServerConfig{ID: "s1", Name: "web-01", Host: "10.0.0.8", Port: 2222, Username: "deploy"},
		"20261208-001",
	)
	rendered := RenderTemplate("java -Dspring.profiles.active=${PROFILE} -jar ${APP_ROOT}/${TASK_NAME}.jar && echo ${HOME} ${SERVER_HOST}:${SERVER_PORT}", vars)
	expected := "java -Dspring.profiles.active=prod -jar /opt/prod/api-svc.jar && echo ${HOME} 10.0.0.8:2222"
	if rendered != expected {
		t.Fatalf("unexpected rendered template:\ngot:  %q\nwant: %q", rendered, expected)
	}

	root := filepath.Join(t.TempDir(), "projects")
	if got := ResolveWorkDir(root, "backend/api", "sub"); got != filepath.Join(root, "backend/api", "sub") {
		t.Fatalf("unexpected relative ResolveWorkDir: %q", got)
	}
	abs := filepath.Join(t.TempDir(), "abs-app")
	if got := ResolveWorkDir(root, abs, ""); got != abs {
		t.Fatalf("expected abs task dir preserved, got %q", got)
	}
	if got := ResolveWorkDir(root, "~/repo", ""); got != "~/repo" {
		t.Fatalf("expected home-anchored dir preserved, got %q", got)
	}

	wsDir := t.TempDir()
	dn := false
	if err := SaveSettings(wsDir, &Settings{MaxWorkers: 8, WorkspaceRoot: root, DesktopNotify: &dn}); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}
	loaded, err := LoadSettings(wsDir)
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if loaded.WorkspaceRoot != root || loaded.EffectiveDesktopNotify() {
		t.Fatalf("unexpected reloaded settings: root=%q notify=%v", loaded.WorkspaceRoot, loaded.EffectiveDesktopNotify())
	}
}
