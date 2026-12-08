package deployer

import (
	"strings"
	"testing"
)

func TestValidateEnvKeyAndValue(t *testing.T) {
	validKeys := []string{"JAVA_HOME", "_PRIVATE_VAR", "A1_B2", "PATH"}
	for _, k := range validKeys {
		if err := ValidateEnvKey(k); err != nil {
			t.Errorf("expected key %q to be valid, got %v", k, err)
		}
	}

	invalidKeys := []string{"", "1ABC", "FOO-BAR", "FOO BAR", "FOO;rm", RemoteEnvSkipGuardVar, "__f"}
	for _, k := range invalidKeys {
		if err := ValidateEnvKey(k); err == nil {
			t.Errorf("expected key %q to be invalid", k)
		}
	}

	if err := ValidateEnvValue("a b 'c' $HOME $(id) `uname`"); err != nil {
		t.Errorf("expected literal characters to pass ValidateEnvValue, got %v", err)
	}
	if err := ValidateEnvValue("line1\nline2"); err == nil {
		t.Errorf("expected newline in value to be rejected")
	}
	if err := ValidateEnvValue("line1\rline2"); err == nil {
		t.Errorf("expected CR in value to be rejected")
	}
	if err := ValidateEnvValue("a\x00b"); err == nil {
		t.Errorf("expected NUL in value to be rejected")
	}
}

func TestProtectedAndSensitiveEnvKeys(t *testing.T) {
	for _, k := range []string{"HOME", "USER", "PATH", "SHELL", "PWD", "SSH_CONNECTION", "SSH_AUTH_SOCK"} {
		if !IsProtectedEnvKey(k) {
			t.Errorf("expected %q to be protected", k)
		}
	}
	if IsProtectedEnvKey("JAVA_HOME") || IsProtectedEnvKey("APP_ENV") {
		t.Errorf("unexpected protected status for normal keys")
	}

	for _, k := range []string{"DB_PASSWORD", "JWT_SECRET", "API_TOKEN", "AWS_ACCESS_KEY_ID", "PRIVATE_KEY", "AUTH_HEADER"} {
		if !IsSensitiveEnvKey(k) {
			t.Errorf("expected %q to be sensitive", k)
		}
	}
	for _, k := range []string{"PWD", "OLDPWD", "PATH", "JAVA_HOME", "NODE_ENV", "PORT"} {
		if IsSensitiveEnvKey(k) {
			t.Errorf("expected %q not to be marked sensitive", k)
		}
	}
}

func TestRenderAndParseManagedEnvFileRoundTrip(t *testing.T) {
	exports := map[string]string{
		"APP_PASS":  `p@ss'w0rd$123$(whoami)`,
		"EMPTY_VAR": "",
		"JAVA_OPTS": "-Xms512m -Xmx1g -Dmsg='hello world'",
		"PATH":      "/opt/jdk/bin:/usr/local/bin:/usr/bin",
		"BACKSLASH": `a\b\c`,
		"BACKTICKS": "`echo pwn`",
		"SEMICOLON": "1;2&&3||4",
	}
	unsets := []string{"HTTP_PROXY", "OLD_DEBUG"}

	rendered, err := RenderManagedEnvFile(exports, unsets)
	if err != nil {
		t.Fatalf("RenderManagedEnvFile failed: %v", err)
	}
	if !strings.HasPrefix(rendered, "# Managed by EasyDeploy") {
		t.Fatalf("missing header comment: %q", rendered)
	}
	if !strings.Contains(rendered, `export APP_PASS='p@ss'\''w0rd$123$(whoami)'`) {
		t.Fatalf("unexpected quoting for APP_PASS:\n%s", rendered)
	}

	parsedExports, parsedUnsets, err := ParseManagedEnvFile(rendered)
	if err != nil {
		t.Fatalf("ParseManagedEnvFile failed: %v", err)
	}
	if len(parsedExports) != len(exports) {
		t.Fatalf("expected %d exports, got %d", len(exports), len(parsedExports))
	}
	for k, want := range exports {
		if got, ok := parsedExports[k]; !ok || got != want {
			t.Errorf("key %s mismatch: got %q (ok=%v), want %q", k, got, ok, want)
		}
	}
	for _, k := range unsets {
		if !parsedUnsets[k] {
			t.Errorf("expected unset %q to be parsed", k)
		}
	}
}

func TestParseEnvDumpNulAndNewline(t *testing.T) {
	nulRaw := []byte("PATH=/usr/bin\x00APP_ENV=prod\x00MULTI=line1\nline2\x00" + RemoteEnvSkipGuardVar + "=1\x00_=env\x00")
	parsedNul := ParseEnvDump(nulRaw, true)
	if parsedNul["PATH"] != "/usr/bin" || parsedNul["APP_ENV"] != "prod" || parsedNul["MULTI"] != "line1\nline2" {
		t.Fatalf("unexpected nul env parse result: %+v", parsedNul)
	}
	if _, ok := parsedNul[RemoteEnvSkipGuardVar]; ok {
		t.Fatalf("guard var should be filtered out")
	}

	nlRaw := []byte("HOME=/home/app\nUSER=app\nEMPTY=\n")
	parsedNL := ParseEnvDump(nlRaw, false)
	if parsedNL["HOME"] != "/home/app" || parsedNL["USER"] != "app" {
		t.Fatalf("unexpected newline env parse result: %+v", parsedNL)
	}
	if v, ok := parsedNL["EMPTY"]; !ok || v != "" {
		t.Fatalf("expected EMPTY key to exist with empty string, got %q (%v)", v, ok)
	}
}

func TestBuildRemoteEnvSnapshotSources(t *testing.T) {
	baseEnv := map[string]string{
		"HOME":       "/home/deploy",
		"JAVA_HOME":  "/usr/lib/jvm/old",
		"HTTP_PROXY": "http://127.0.0.1:7890",
	}
	effectiveEnv := map[string]string{
		"HOME":      "/home/deploy",
		"JAVA_HOME": "/opt/jdk-21",
		"APP_TOKEN": "tok-123",
	}
	managedExports := map[string]string{
		"JAVA_HOME": "/opt/jdk-21",
		"APP_TOKEN": "tok-123",
	}
	managedUnsets := map[string]bool{
		"HTTP_PROXY": true,
	}

	snap := BuildRemoteEnvSnapshot("/home/deploy", "deploy", "/bin/bash", []string{"/home/deploy/.profile"}, baseEnv, effectiveEnv, managedExports, managedUnsets)
	if snap.ManagedFile != "/home/deploy/.easydeploy_env" {
		t.Fatalf("unexpected ManagedFile: %q", snap.ManagedFile)
	}

	byKey := make(map[string]RemoteEnvItem, len(snap.Items))
	for _, it := range snap.Items {
		byKey[it.Key] = it
	}

	if it := byKey["HOME"]; it.Source != EnvSourceInherited || !it.Protected || it.Sensitive {
		t.Errorf("unexpected HOME item: %+v", it)
	}
	if it := byKey["JAVA_HOME"]; it.Source != EnvSourceManagedOverride || !it.HasInherited || it.InheritedValue != "/usr/lib/jvm/old" || it.Value != "/opt/jdk-21" {
		t.Errorf("unexpected JAVA_HOME item: %+v", it)
	}
	if it := byKey["APP_TOKEN"]; it.Source != EnvSourceManagedAdd || it.HasInherited || !it.Sensitive {
		t.Errorf("unexpected APP_TOKEN item: %+v", it)
	}
	if it := byKey["HTTP_PROXY"]; it.Source != EnvSourceManagedUnset || !it.HasInherited || it.InheritedValue != "http://127.0.0.1:7890" || it.Value != "" {
		t.Errorf("unexpected HTTP_PROXY item: %+v", it)
	}
}

func TestValidateRemoteEnvApplyRequest(t *testing.T) {
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{}); err == nil {
		t.Fatalf("expected empty request error")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{Unset: []string{"PATH"}}); err == nil {
		t.Fatalf("expected protected key PATH unset to fail")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{Unset: []string{"SSH_CONNECTION"}}); err == nil {
		t.Fatalf("expected protected key SSH_CONNECTION unset to fail")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{
		Set:   map[string]string{"FOO": "1"},
		Unset: []string{"FOO"},
	}); err == nil {
		t.Fatalf("expected conflict between Set and Unset to fail")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{
		Set:    map[string]string{"PATH": "/opt/bin:/usr/bin", "APP_ENV": "prod"},
		Unset:  []string{"HTTP_PROXY"},
		Remove: []string{"OLD_KEY"},
	}); err != nil {
		t.Fatalf("expected valid request to pass, got %v", err)
	}

	// Replace 模式校验：允许空配置（清空托管文件）、拒绝同时传入 Remove、拒绝冲突与受保护键 unset
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{Replace: true}); err != nil {
		t.Fatalf("expected empty replace request to pass, got %v", err)
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{
		Replace: true,
		Remove:  []string{"OLD_KEY"},
	}); err == nil {
		t.Fatalf("expected replace request with remove list to fail")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{
		Replace: true,
		Unset:   []string{"HOME"},
	}); err == nil {
		t.Fatalf("expected replace request with protected unset to fail")
	}
	if err := ValidateRemoteEnvApplyRequest(RemoteEnvApplyRequest{
		Replace: true,
		Set:     map[string]string{"DUP": "1"},
		Unset:   []string{"DUP"},
	}); err == nil {
		t.Fatalf("expected replace request with Set/Unset conflict to fail")
	}

	// 空集合渲染校验
	emptyRendered, err := RenderManagedEnvFile(nil, nil)
	if err != nil {
		t.Fatalf("RenderManagedEnvFile(nil, nil) failed: %v", err)
	}
	parsedExports, parsedUnsets, err := ParseManagedEnvFile(emptyRendered)
	if err != nil || len(parsedExports) != 0 || len(parsedUnsets) != 0 {
		t.Fatalf("unexpected parse result for empty rendered file: exports=%v unsets=%v err=%v", parsedExports, parsedUnsets, err)
	}
}

func TestGeneratedScriptsSafetyContracts(t *testing.T) {
	probe := buildProbeScript("abcdef123456")
	if !strings.Contains(probe, RemoteEnvSkipGuardVar) || !strings.Contains(probe, "env -0") {
		t.Fatalf("probe script missing expected guard or env -0: %s", probe)
	}

	apply := buildApplyScript("# Managed by EasyDeploy\nexport FOO='bar'\n", "__ED_EOF_TEST__")
	if strings.Contains(apply, ".bak") {
		t.Fatalf("apply script must not leave .bak backup files")
	}
	if !strings.Contains(apply, `sh -n "$__ed_tmp_env"`) {
		t.Fatalf("apply script must run sh -n syntax precheck")
	}
	if !strings.Contains(apply, `__ed_mount_rc "$HOME/.profile" 1`) {
		t.Fatalf("apply script must allow creating ~/.profile when missing")
	}
	for _, rc := range []string{".bash_profile", ".bash_login", ".bashrc", ".zshrc"} {
		want := `__ed_mount_rc "$HOME/` + rc + `" 0`
		if !strings.Contains(apply, want) {
			t.Fatalf("apply script must not create %s when absent", rc)
		}
	}
}
