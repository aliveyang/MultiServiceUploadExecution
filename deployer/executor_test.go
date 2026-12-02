package deployer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func captureDeployerLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := logger.OnLog
	logger.OnLog = func(line string) { buf.WriteString(line + "\n") }
	t.Cleanup(func() { logger.OnLog = prev })
	return buf
}

func TestExecuteLocalCommandWithWorkDir(t *testing.T) {
	buf := captureDeployerLog(t)
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "work.txt")
	if err := os.WriteFile(marker, []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}

	log := logger.NewServiceLogger("test-task", 0)
	cmd := "ls work.txt"
	if runtime.GOOS == "windows" {
		cmd = "dir /b work.txt"
	}
	var lines []string
	err := ExecuteLocalCommandDirContext(context.Background(), cmd, tmp, nil, log, func(l string) {
		lines = append(lines, l)
	})
	if err != nil {
		t.Fatalf("ExecuteLocalCommandDirContext failed: %v", err)
	}
	if !strings.Contains(buf.String(), "work.txt") || !strings.Contains(strings.Join(lines, "\n"), "work.txt") {
		t.Fatalf("expected work.txt in output, got %q", buf.String())
	}
}

func TestExecuteLocalCommandEnvContext(t *testing.T) {
	buf := captureDeployerLog(t)
	log := logger.NewServiceLogger("test-task", 0)
	extraEnv := []string{"DEPLOY_HOOK_PROBE=probe-value-ok"}
	cmd := "echo $DEPLOY_HOOK_PROBE"
	if runtime.GOOS == "windows" {
		cmd = "echo %DEPLOY_HOOK_PROBE%"
	}
	if err := ExecuteLocalCommandEnvContext(context.Background(), cmd, log, extraEnv); err != nil {
		t.Fatalf("ExecuteLocalCommandEnvContext failed: %v", err)
	}
	if !strings.Contains(buf.String(), "probe-value-ok") {
		t.Errorf("expected child process to see injected env, got %q", buf.String())
	}
}

func TestDecodeConsoleBytes(t *testing.T) {
	gbkBytes, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("部署完成，服务重启成功"))
	if err != nil {
		t.Fatalf("GBK encode failed: %v", err)
	}
	if got := decodeConsoleBytes(gbkBytes); got != "部署完成，服务重启成功" {
		t.Errorf("GBK decode failed, got %q", got)
	}
	if got := decodeConsoleBytes([]byte("中文UTF-8输出")); got != "中文UTF-8输出" {
		t.Errorf("UTF-8 passthrough failed, got %q", got)
	}
}

func TestExecuteLocalCommandChineseOutput(t *testing.T) {
	buf := captureDeployerLog(t)
	log := logger.NewServiceLogger("test-task", 0)
	if err := ExecuteLocalCommandContext(context.Background(), "echo 中文部署测试-部署完成", log); err != nil {
		t.Fatalf("ExecuteLocalCommandContext failed: %v", err)
	}
	if !strings.Contains(buf.String(), "中文部署测试-部署完成") {
		t.Errorf("expected proper Chinese output, got %q", buf.String())
	}
}

func TestExecuteLocalCommandContextCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	log := logger.NewServiceLogger("test-task", 0)
	cmd := "sleep 5"
	if runtime.GOOS == "windows" {
		cmd = "powershell -Command Start-Sleep -Seconds 5"
	}
	err := ExecuteLocalCommandContext(ctx, cmd, log)
	if err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected cancellation error, got: %v", err)
	}
}

func TestTestSSHConnectivityFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	cfg := config.ServerConfig{
		Host:           "127.0.0.1",
		Port:           65432,
		Username:       "invalid",
		Password:       "invalid",
		ConnectTimeout: 1,
	}
	_, _, err := TestSSHConnectivity(ctx, cfg, nil)
	if err == nil {
		t.Fatalf("expected error connecting to non-existent SSH server")
	}
}
