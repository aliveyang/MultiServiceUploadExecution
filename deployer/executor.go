package deployer

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"

	"golang.org/x/crypto/ssh"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// ExecuteLocalCommandContext 在本地执行命令（无额外目录与行回调）
func ExecuteLocalCommandContext(ctx context.Context, command string, log *logger.ServiceLogger) error {
	return ExecuteLocalCommandDirContext(ctx, command, "", nil, log, nil)
}

// ExecuteLocalCommandEnvContext 在本地执行命令并追加环境变量
func ExecuteLocalCommandEnvContext(ctx context.Context, command string, log *logger.ServiceLogger, extraEnv []string) error {
	return ExecuteLocalCommandDirContext(ctx, command, "", extraEnv, log, nil)
}

// ExecuteLocalCommandDirContext 在指定工作目录下执行本地命令（支持多行命令按行顺序执行、UTF-8/GBK 自动转码及 Context 取消）
func ExecuteLocalCommandDirContext(ctx context.Context, command, workDir string, extraEnv []string, log *logger.ServiceLogger, onLine func(string)) error {
	if log == nil {
		log = logger.NewServiceLogger("Local", 0)
	}
	dir := strings.TrimSpace(workDir)
	if dir != "" {
		fi, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("工作目录 %q 不可访问: %w", dir, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("工作目录 %q 不是有效文件夹", dir)
		}
	}

	lines := splitCommandLines(command)
	if len(lines) == 0 {
		return nil
	}

	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("本地命令被中止: %w", err)
		}
		if err := runSingleLocalLine(ctx, line, dir, extraEnv, log, onLine); err != nil {
			return err
		}
	}
	return nil
}

func splitCommandLines(command string) []string {
	raw := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.EqualFold(trimmed, "REM") || strings.HasPrefix(strings.ToUpper(trimmed), "REM ") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func runSingleLocalLine(ctx context.Context, line, workDir string, extraEnv []string, log *logger.ServiceLogger, onLine func(string)) error {
	log.Info("[本地] %s", line)
	if onLine != nil {
		onLine("$ " + line)
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// 强制切换代码页为 65001 (UTF-8)，其余程序输出若为 GBK 由 decodeConsoleBytes 兜底转码
		cmd = exec.CommandContext(ctx, "cmd.exe", "/C", "chcp 65001 >nul 2>&1 && "+line)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", line)
	}
	configureLocalCmd(cmd)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}

	var lineMu sync.Mutex
	emit := func(text string) {
		log.CommandOutput(text)
		if onLine != nil {
			lineMu.Lock()
			onLine(text)
			lineMu.Unlock()
		}
	}

	stdoutW := &lineStreamWriter{emit: emit}
	stderrW := &lineStreamWriter{emit: emit}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	err := cmd.Run()
	stdoutW.Flush()
	stderrW.Flush()

	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("本地命令 %q canceled: %w", line, ctx.Err())
		}
		return fmt.Errorf("本地命令 %q 执行失败: %w", line, err)
	}
	return nil
}

// SSHClient 封装 SSH 连接客户端
type SSHClient struct {
	client      *ssh.Client
	server      config.ServerConfig
	log         *logger.ServiceLogger
	fingerprint string
}

// NewSSHClientContext 建立 SSH 连接，支持私钥/密码认证、SHA256 主机指纹强校验与 Context 中断
func NewSSHClientContext(ctx context.Context, server config.ServerConfig, log *logger.ServiceLogger) (*SSHClient, error) {
	if log == nil {
		log = logger.NewServiceLogger("SSH", 0)
	}
	authMethods := make([]ssh.AuthMethod, 0, 2)
	authType := strings.ToLower(strings.TrimSpace(server.AuthType))
	useKey := authType == "key" || (authType == "" && strings.TrimSpace(server.PrivateKeyPath) != "")
	usePwd := authType == "password" || (authType == "" && server.Password != "")

	if useKey && strings.TrimSpace(server.PrivateKeyPath) != "" {
		keyBytes, err := os.ReadFile(server.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("读取私钥文件 %q 失败: %w", server.PrivateKeyPath, err)
		}
		var signer ssh.Signer
		if server.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(server.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(keyBytes)
		}
		if err != nil {
			return nil, fmt.Errorf("解析私钥失败: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}

	if usePwd && server.Password != "" {
		authMethods = append(authMethods, ssh.Password(server.Password))
	}
	if len(authMethods) == 0 {
		return nil, fmt.Errorf("未配置有效的 SSH 认证凭据（密码或私钥）")
	}

	timeout := time.Duration(server.ConnectTimeout) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	var peerFingerprint string
	expected := strings.TrimSpace(server.HostKeyFingerprint)
	hostKeyCallback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		peerFingerprint = ssh.FingerprintSHA256(key)
		if expected != "" && peerFingerprint != expected {
			return fmt.Errorf("主机指纹不匹配 (%s): 期望 %s, 实际 %s", hostname, expected, peerFingerprint)
		}
		return nil
	}
	if expected == "" {
		log.Info("[提示] 当前未固定主机指纹，建议测通后保存 SHA256 指纹以防范中间人攻击")
	}

	sshConfig := &ssh.ClientConfig{
		User:            server.Username,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}

	port := server.Port
	if port <= 0 {
		port = 22
	}
	addr := net.JoinHostPort(server.Host, fmt.Sprintf("%d", port))
	log.Info("正在连接 SSH %s@%s ...", server.Username, addr)

	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("连接服务器 %s 失败: %w", addr, err)
	}

	// 为 SSH 握手设置总超时与 Context 取消监听，避免握手卡死无法中止
	_ = conn.SetDeadline(time.Now().Add(timeout))
	stopHandshakeWatch := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	ncc, chans, reqs, err := ssh.NewClientConn(conn, addr, sshConfig)
	stopHandshakeWatch()
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SSH 连接被中止 (%s): %w", addr, ctx.Err())
		}
		return nil, fmt.Errorf("SSH 握手或认证失败 (%s): %w", addr, err)
	}
	if err := ctx.Err(); err != nil {
		_ = ncc.Close()
		return nil, fmt.Errorf("SSH 连接被中止 (%s): %w", addr, err)
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(ncc, chans, reqs)

	log.Success("SSH 已连接 %s", addr)
	return &SSHClient{
		client:      client,
		server:      server,
		log:         log,
		fingerprint: peerFingerprint,
	}, nil
}

// Fingerprint 返回握手过程中获取到的对端公钥 SHA256 指纹
func (s *SSHClient) Fingerprint() string {
	return s.fingerprint
}

// Dial 通过已建立的 SSH 隧道拨号目标地址（供远端健康检查复用）
func (s *SSHClient) Dial(network, addr string) (net.Conn, error) {
	if s.client == nil {
		return nil, fmt.Errorf("SSH 连接尚未初始化")
	}
	return s.client.Dial(network, addr)
}

// Close 关闭 SSH 连接
func (s *SSHClient) Close() error {
	if s.client != nil {
		return s.client.Close()
	}
	return nil
}

// TestSSHConnectivity 测试 SSH 连通性并返回连接耗时（毫秒）与对端 SHA256 指纹
func TestSSHConnectivity(ctx context.Context, server config.ServerConfig, log *logger.ServiceLogger) (int64, string, error) {
	start := time.Now()
	client, err := NewSSHClientContext(ctx, server, log)
	if err != nil {
		return 0, "", err
	}
	fp := client.Fingerprint()
	_ = client.Close()
	return time.Since(start).Milliseconds(), fp, nil
}

// ExecuteRemoteCommandContext 在远端服务器执行命令，支持实时流式回调与 Context 中断
func (s *SSHClient) ExecuteRemoteCommandContext(ctx context.Context, command string, onLine func(string)) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("远端命令被中止 (canceled): %w", err)
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return nil
	}
	s.log.Info("[远端] %s", trimmed)
	if onLine != nil {
		onLine("$ " + trimmed)
	}

	session, err := s.client.NewSession()
	if err != nil {
		return fmt.Errorf("创建 SSH 会话失败: %w", err)
	}
	defer session.Close()

	stdout, err := session.StdoutPipe()
	if err != nil {
		return fmt.Errorf("获取远端标准输出失败: %w", err)
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return fmt.Errorf("获取远端标准错误失败: %w", err)
	}

	var lineMu sync.Mutex
	emit := func(text string) {
		s.log.CommandOutput(text)
		if onLine != nil {
			lineMu.Lock()
			onLine(text)
			lineMu.Unlock()
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); streamOutputFn(stdout, emit) }()
	go func() { defer wg.Done(); streamOutputFn(stderr, emit) }()

	stopCmdWatch := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
	})
	defer stopCmdWatch()

	if err := session.Run(trimmed); err != nil {
		wg.Wait()
		if ctx.Err() != nil {
			return fmt.Errorf("远端命令被中止 (canceled): %w", ctx.Err())
		}
		return fmt.Errorf("远端命令执行失败: %w", err)
	}

	wg.Wait()
	return nil
}

const maxLineChunk = 4 * 1024 * 1024

func emitDecodedLine(raw []byte, emit func(string)) {
	trimmedBytes := bytes.TrimRight(raw, "\r\n")
	if len(trimmedBytes) == 0 {
		return
	}
	line := decodeConsoleBytes(trimmedBytes)
	if strings.TrimSpace(line) != "" {
		emit(line)
	}
}

type lineStreamWriter struct {
	buf  []byte
	emit func(string)
}

func (w *lineStreamWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		if idx := bytes.IndexByte(p, '\n'); idx >= 0 {
			w.buf = append(w.buf, p[:idx+1]...)
			emitDecodedLine(w.buf, w.emit)
			w.buf = w.buf[:0]
			p = p[idx+1:]
		} else {
			w.buf = append(w.buf, p...)
			if len(w.buf) >= maxLineChunk {
				emitDecodedLine(w.buf, w.emit)
				w.buf = w.buf[:0]
			}
			break
		}
	}
	return total, nil
}

func (w *lineStreamWriter) Flush() {
	if len(w.buf) > 0 {
		emitDecodedLine(w.buf, w.emit)
		w.buf = w.buf[:0]
	}
}

func streamOutputFn(r io.Reader, emit func(string)) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var lineBuf []byte

	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > 0 {
			lineBuf = append(lineBuf, frag...)
		}
		if err == bufio.ErrBufferFull {
			if len(lineBuf) >= maxLineChunk {
				emitDecodedLine(lineBuf, emit)
				lineBuf = lineBuf[:0]
			}
			continue
		}
		if len(lineBuf) > 0 {
			emitDecodedLine(lineBuf, emit)
			lineBuf = lineBuf[:0]
		}
		if err != nil {
			break
		}
	}
}

// decodeConsoleBytes 编码兜底转码：合法 UTF-8 直接放行；非 UTF-8 字节按 GBK 解码
func decodeConsoleBytes(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(decoded)
	}
	return string(b)
}
