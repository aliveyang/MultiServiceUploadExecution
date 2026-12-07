package deployer

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) WriteString(str string) {
	s.mu.Lock()
	s.buf.WriteString(str)
	s.mu.Unlock()
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func captureDeployerLog(t *testing.T) *safeBuffer {
	t.Helper()
	sb := &safeBuffer{}
	prev := logger.GetOnLog()
	logger.SetOnLog(func(line string) { sb.WriteString(line + "\n") })
	t.Cleanup(func() { logger.SetOnLog(prev) })
	return sb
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
	gbkBytes := []byte{0xb2, 0xbf, 0xca, 0xf0, 0xcd, 0xea, 0xb3, 0xc9, 0xa3, 0xac, 0xb7, 0xfe, 0xce, 0xf1, 0xd6, 0xd8, 0xc6, 0xf4, 0xb3, 0xc9, 0xb9, 0xa6}
	if runtime.GOOS == "windows" {
		if got := decodeConsoleBytes(gbkBytes); got != "部署完成，服务重启成功" {
			t.Errorf("GBK decode failed, got %q", got)
		}
		if got := decodeConsoleBytes([]byte{0xb2, 0xbf, 0x00, 0xca, 0xf0}); got != "部\x00署" {
			t.Errorf("GBK with embedded NUL failed, got %q", got)
		}
		if got := decodeConsoleBytes([]byte{0xff, 0xfe}); got == "" || !utf8.ValidString(got) {
			t.Errorf("invalid GBK fallback failed, got %q", got)
		}
	} else {
		if got := decodeConsoleBytes(gbkBytes); got != string(gbkBytes) {
			t.Errorf("non-windows GBK fallback failed, got %q", got)
		}
	}
	if got := decodeConsoleBytes([]byte("中文UTF-8输出")); got != "中文UTF-8输出" {
		t.Errorf("UTF-8 passthrough failed, got %q", got)
	}
	if got := decodeConsoleBytes(nil); got != "" {
		t.Errorf("empty slice decode failed, got %q", got)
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

func TestStreamOutputLongLine(t *testing.T) {
	longLine := strings.Repeat("A", 1500*1024) + "\nafter-long-line\n"
	var lines []string
	streamOutputFn(strings.NewReader(longLine), func(line string) {
		lines = append(lines, line)
	})
	if len(lines) < 2 || lines[len(lines)-1] != "after-long-line" {
		t.Fatalf("expected streamOutputFn to continue after >1MB line, got %d lines, last=%q", len(lines), func() string {
			if len(lines) == 0 {
				return ""
			}
			return lines[len(lines)-1]
		}())
	}
}

func TestNewSSHClientContextAuthAndCancel(t *testing.T) {
	// 1. 无任何凭据应直接报错
	_, err := NewSSHClientContext(context.Background(), config.ServerConfig{
		Host: "127.0.0.1", Port: 22, Username: "root",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "认证凭据") {
		t.Fatalf("expected empty credential error, got %v", err)
	}

	// 2. TCP 连接建立但握手卡死时，ctx 超时必须立即中断握手
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			// 保持连接不发送 SSH banner，模拟握手挂起
			time.AfterFunc(2*time.Second, func() { _ = c.Close() })
		}
	}()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = NewSSHClientContext(ctx, config.ServerConfig{
		Host: "127.0.0.1", Port: port, Username: "tester", Password: "secret", ConnectTimeout: 10,
	}, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected stalled handshake to fail on context timeout")
	}
	if elapsed > time.Second {
		t.Fatalf("expected handshake cancellation within 1s, took %v", elapsed)
	}
}

func TestRunHealthCheckInvalidURLFastFail(t *testing.T) {
	start := time.Now()
	err := RunHealthCheck(context.Background(), nil, config.ServerConfig{}, config.StepConfig{
		CheckMode:  "http",
		CheckURL:   "://bad-url",
		TimeoutSec: 60,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "格式无效") {
		t.Fatalf("expected invalid URL error, got %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("expected fast fail on invalid URL, took %v", time.Since(start))
	}
}

func TestExpandLocalPathAndRemoteNormalization(t *testing.T) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := expandLocalPath("~"); got != home {
			t.Errorf("expandLocalPath(~) = %q, want %q", got, home)
		}
		want := filepath.Join(home, ".ssh", "id_ed25519")
		if got := expandLocalPath("~/.ssh/id_ed25519"); got != want {
			t.Errorf("expandLocalPath(~/.ssh/id_ed25519) = %q, want %q", got, want)
		}
	}
	if got := expandLocalPath("/opt/keys/id_rsa"); got != "/opt/keys/id_rsa" {
		t.Errorf("expected absolute path untouched, got %q", got)
	}

	norm := normalizeRemoteCommand("  cd /opt/app\r\nnohup java -jar app.jar\r\n  ")
	if strings.Contains(norm, "\r") || norm != "cd /opt/app\nnohup java -jar app.jar" {
		t.Fatalf("unexpected normalized remote command: %q", norm)
	}
	wrapped := wrapRemoteCommandWithProfile(norm)
	if !strings.Contains(wrapped, "/etc/profile") || !strings.Contains(wrapped, norm) {
		t.Fatalf("unexpected profile wrapper: %q", wrapped)
	}
	profIdx := strings.Index(wrapped, `"$HOME/.profile"`)
	easyIdx := strings.Index(wrapped, `"$HOME/.easydeploy_env"`)
	if profIdx < 0 || easyIdx < 0 || easyIdx <= profIdx {
		t.Fatalf("expected $HOME/.easydeploy_env after $HOME/.profile in profile wrapper, got %q", wrapped)
	}
}

func TestExecuteLocalMultiLineStatePropagation(t *testing.T) {
	baseDir := t.TempDir()
	subDir := filepath.Join(baseDir, "sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "hello.txt"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}

	var cmd string
	if runtime.GOOS == "windows" {
		cmd = "cd sub\nset MY_MULTI_ENV=multi\nset MY_MULTI_ENV=%MY_MULTI_ENV%-ok\nif exist hello.txt echo FOUND_%MY_MULTI_ENV%"
	} else {
		cmd = "cd sub\nexport MY_MULTI_ENV=multi\nexport MY_MULTI_ENV=\"${MY_MULTI_ENV}-ok\"\ntest -f hello.txt && echo FOUND_${MY_MULTI_ENV}"
	}

	var lines []string
	err := ExecuteLocalCommandDirContext(context.Background(), cmd, baseDir, nil, logger.NewServiceLogger("test", 0), func(l string) {
		lines = append(lines, l)
	})
	if err != nil {
		t.Fatalf("ExecuteLocalCommandDirContext failed: %v", err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "FOUND_multi-ok") {
		t.Fatalf("expected cross-line cd and env to take effect, got:\n%s", joined)
	}
}
