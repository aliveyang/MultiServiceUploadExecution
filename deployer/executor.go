package deployer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"

	"golang.org/x/crypto/ssh"
)

// ExecuteLocalCommandContext 在本地执行命令（无额外目录与行回调）
func ExecuteLocalCommandContext(ctx context.Context, command string, log *logger.ServiceLogger) error {
	return ExecuteLocalCommandDirContext(ctx, command, "", nil, log, nil)
}

// ExecuteLocalCommandEnvContext 在本地执行命令并追加环境变量
func ExecuteLocalCommandEnvContext(ctx context.Context, command string, log *logger.ServiceLogger, extraEnv []string) error {
	return ExecuteLocalCommandDirContext(ctx, command, "", extraEnv, log, nil)
}

// ExecuteLocalCommandDirContext 在指定工作目录下执行本地命令（支持多行命令按行顺序执行、跨行 cd/环境变量传递、UTF-8/GBK 自动转码及 Context 取消）
func ExecuteLocalCommandDirContext(ctx context.Context, command, workDir string, extraEnv []string, log *logger.ServiceLogger, onLine func(string)) error {
	if log == nil {
		log = logger.NewServiceLogger("Local", 0)
	}
	curDir := strings.TrimSpace(workDir)
	if curDir != "" {
		fi, err := os.Stat(curDir)
		if err != nil {
			return fmt.Errorf("工作目录 %q 不可访问: %w", curDir, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("工作目录 %q 不是有效文件夹", curDir)
		}
	}

	lines := splitCommandLines(command)
	if len(lines) == 0 {
		return nil
	}

	envMap := make(map[string]string)
	var envOrder []string
	setEnvKV := func(k, v string) {
		if _, exists := envMap[k]; !exists {
			envOrder = append(envOrder, k)
		}
		envMap[k] = v
	}
	for _, kv := range extraEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			setEnvKV(k, v)
		}
	}
	buildExtraEnv := func() []string {
		if len(envOrder) == 0 {
			return nil
		}
		out := make([]string, 0, len(envOrder))
		for _, k := range envOrder {
			out = append(out, k+"="+envMap[k])
		}
		return out
	}

	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("本地命令被中止: %w", err)
		}
		if nextDir, handled, err := tryHandleLocalCd(line, curDir, envMap); handled {
			if err != nil {
				return err
			}
			curDir = nextDir
			log.Info("[本地] cd %s", curDir)
			if onLine != nil {
				onLine("$ " + line)
			}
			continue
		}
		if k, v, handled := tryParseLocalEnvAssign(line, envMap); handled {
			setEnvKV(k, v)
			log.Info("[本地] %s", line)
			if onLine != nil {
				onLine("$ " + line)
			}
			continue
		}
		if err := runSingleLocalLine(ctx, line, curDir, buildExtraEnv(), log, onLine); err != nil {
			return err
		}
	}
	return nil
}

func hasShellChainOrRedirect(line string) bool {
	return strings.Contains(line, "&&") || strings.Contains(line, "||") ||
		strings.ContainsAny(line, "|&;><")
}

func stripOuterQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func lookupLocalEnvVar(name string, envMap map[string]string) (string, bool) {
	if runtime.GOOS == "windows" {
		for k, v := range envMap {
			if strings.EqualFold(k, name) {
				return v, true
			}
		}
		for _, item := range os.Environ() {
			if k, v, ok := strings.Cut(item, "="); ok && strings.EqualFold(k, name) {
				return v, true
			}
		}
		return "", false
	}
	if v, ok := envMap[name]; ok {
		return v, true
	}
	return os.LookupEnv(name)
}

func expandLocalEnvRefs(val string, envMap map[string]string) string {
	if val == "" {
		return val
	}
	if runtime.GOOS == "windows" {
		var b strings.Builder
		b.Grow(len(val))
		for i := 0; i < len(val); {
			if val[i] == '%' {
				if end := strings.IndexByte(val[i+1:], '%'); end > 0 {
					name := val[i+1 : i+1+end]
					if v, ok := lookupLocalEnvVar(name, envMap); ok {
						b.WriteString(v)
						i = i + 1 + end + 1
						continue
					}
				}
			}
			b.WriteByte(val[i])
			i++
		}
		return b.String()
	}
	return os.Expand(val, func(name string) string {
		v, _ := lookupLocalEnvVar(name, envMap)
		return v
	})
}

func tryHandleLocalCd(line, curDir string, envMap map[string]string) (string, bool, error) {
	if hasShellChainOrRedirect(line) {
		return "", false, nil
	}
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "cd ") && !strings.HasPrefix(lower, "cd\t") {
		return "", false, nil
	}
	arg := strings.TrimSpace(trimmed[2:])
	if runtime.GOOS == "windows" && len(arg) >= 2 && strings.EqualFold(arg[:2], "/d") && (len(arg) == 2 || arg[2] == ' ' || arg[2] == '\t') {
		arg = strings.TrimSpace(arg[2:])
	}
	arg = expandLocalPath(expandLocalEnvRefs(stripOuterQuotes(arg), envMap))
	if arg == "" {
		return "", false, nil
	}
	target := arg
	if !filepath.IsAbs(target) && curDir != "" {
		target = filepath.Join(curDir, target)
	}
	absTarget, err := filepath.Abs(target)
	if err == nil {
		target = absTarget
	}
	fi, err := os.Stat(target)
	if err != nil {
		return "", true, fmt.Errorf("切换目录 %q 失败: %w", target, err)
	}
	if !fi.IsDir() {
		return "", true, fmt.Errorf("切换目录失败：%q 不是有效文件夹", target)
	}
	return target, true, nil
}

func tryParseLocalEnvAssign(line string, envMap map[string]string) (string, string, bool) {
	if hasShellChainOrRedirect(line) {
		return "", "", false
	}
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	var expr string
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(lower, "set ") && !strings.HasPrefix(lower, "set\t") {
			return "", "", false
		}
		expr = strings.TrimSpace(trimmed[3:])
		if strings.HasPrefix(strings.ToLower(expr), "/p ") || strings.HasPrefix(strings.ToLower(expr), "/a ") {
			return "", "", false
		}
	} else {
		if !strings.HasPrefix(trimmed, "export ") && !strings.HasPrefix(trimmed, "export\t") {
			return "", "", false
		}
		expr = strings.TrimSpace(trimmed[6:])
	}
	k, v, ok := strings.Cut(expr, "=")
	k = strings.TrimSpace(k)
	if !ok || k == "" || strings.ContainsAny(k, " \t") {
		return "", "", false
	}
	return k, expandLocalEnvRefs(stripOuterQuotes(v), envMap), true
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
		cmd.Env = mergeEnvSlice(os.Environ(), extraEnv)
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
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("本地命令 %q 执行超时 (canceled): %w", line, ctx.Err())
			}
			return fmt.Errorf("本地命令 %q canceled: %w", line, ctx.Err())
		}
		return fmt.Errorf("本地命令 %q 执行失败: %w", line, err)
	}
	return nil
}

func mergeEnvSlice(base, overrides []string) []string {
	idxMap := make(map[string]int, len(base))
	res := make([]string, 0, len(base)+len(overrides))
	keyNorm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, item := range base {
		if k, _, ok := strings.Cut(item, "="); ok {
			idxMap[keyNorm(k)] = len(res)
		}
		res = append(res, item)
	}
	for _, item := range overrides {
		if k, _, ok := strings.Cut(item, "="); ok {
			nk := keyNorm(k)
			if pos, exists := idxMap[nk]; exists {
				res[pos] = item
				continue
			}
			idxMap[nk] = len(res)
		}
		res = append(res, item)
	}
	return res
}

func expandLocalPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return trimmed
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}

// SSHClient 封装 SSH 连接客户端（支持跳板机父连接生命周期联动）
type SSHClient struct {
	client        *ssh.Client
	parent        *SSHClient
	server        config.ServerConfig
	log           *logger.ServiceLogger
	fingerprint   string
	stopKeepalive chan struct{}
	closeOnce     sync.Once
}

// NewSSHClientContext 建立 SSH 连接，支持跳板机链、私钥/密码认证、KeyboardInteractive、SHA256 主机指纹强校验与 Context 中断
func NewSSHClientContext(ctx context.Context, server config.ServerConfig, log *logger.ServiceLogger) (*SSHClient, error) {
	return dialSSHClient(ctx, server, log, 0)
}

func dialSSHClient(ctx context.Context, server config.ServerConfig, log *logger.ServiceLogger, depth int) (*SSHClient, error) {
	if log == nil {
		log = logger.NewServiceLogger("SSH", 0)
	}
	if depth > 3 {
		return nil, fmt.Errorf("跳板机链路不能超过 3 跳")
	}
	authMethods := make([]ssh.AuthMethod, 0, 3)
	authType := strings.ToLower(strings.TrimSpace(server.AuthType))
	useKey := authType == "key" || (authType == "" && strings.TrimSpace(server.PrivateKeyPath) != "")
	usePwd := authType == "password" || (authType == "" && server.Password != "")

	if useKey && strings.TrimSpace(server.PrivateKeyPath) != "" {
		keyPath := expandLocalPath(server.PrivateKeyPath)
		keyBytes, err := os.ReadFile(keyPath)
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
		pwd := server.Password
		authMethods = append(authMethods,
			ssh.Password(pwd),
			ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = pwd
				}
				return answers, nil
			}),
		)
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

	var parent *SSHClient
	var conn net.Conn
	var err error
	if server.JumpServer != nil {
		log.Info("正在通过跳板机 %s (%s) 连接 %s@%s ...", server.JumpServer.Name, server.JumpServer.Host, server.Username, addr)
		parent, err = dialSSHClient(ctx, *server.JumpServer, log, depth+1)
		if err != nil {
			return nil, fmt.Errorf("连接跳板机 %s 失败: %w", server.JumpServer.Host, err)
		}
		dCtx, dCancel := context.WithTimeout(ctx, timeout)
		conn, err = dialWithContext(dCtx, func() (net.Conn, error) {
			return parent.Dial("tcp", addr)
		})
		dCancel()
		if err != nil {
			_ = parent.Close()
			return nil, fmt.Errorf("经由跳板机连接 %s 失败: %w", addr, err)
		}
	} else {
		log.Info("正在连接 SSH %s@%s ...", server.Username, addr)
		d := net.Dialer{Timeout: timeout}
		conn, err = d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("连接服务器 %s 失败: %w", addr, err)
		}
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
		if parent != nil {
			_ = parent.Close()
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SSH 连接被中止 (%s): %w", addr, ctx.Err())
		}
		return nil, fmt.Errorf("SSH 握手或认证失败 (%s): %w", addr, err)
	}
	if err := ctx.Err(); err != nil {
		_ = ncc.Close()
		if parent != nil {
			_ = parent.Close()
		}
		return nil, fmt.Errorf("SSH 连接被中止 (%s): %w", addr, err)
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(ncc, chans, reqs)

	sc := &SSHClient{
		client:        client,
		parent:        parent,
		server:        server,
		log:           log,
		fingerprint:   peerFingerprint,
		stopKeepalive: make(chan struct{}),
	}
	go sc.keepaliveLoop()

	log.Success("SSH 已连接 %s", addr)
	return sc, nil
}

func (s *SSHClient) keepaliveLoop() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopKeepalive:
			return
		case <-ticker.C:
			if s.client == nil {
				return
			}
			_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
			if err != nil {
				return
			}
		}
	}
}

// IsAlive 检测当前 SSH 连接是否仍然存活
func (s *SSHClient) IsAlive() bool {
	if s == nil || s.client == nil {
		return false
	}
	resCh := make(chan bool, 1)
	go func() {
		_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
		resCh <- (err == nil)
	}()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case ok := <-resCh:
		return ok
	case <-timer.C:
		return false
	}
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

// Close 关闭 SSH 连接并停止 KeepAlive 心跳协程（含关联跳板机）
func (s *SSHClient) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.stopKeepalive != nil {
			close(s.stopKeepalive)
		}
		if s.client != nil {
			err = s.client.Close()
		}
		if s.parent != nil {
			if pErr := s.parent.Close(); err == nil {
				err = pErr
			}
		}
	})
	return err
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

func normalizeRemoteCommand(command string) string {
	normalized := strings.ReplaceAll(command, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "")
	return strings.TrimSpace(normalized)
}

func wrapRemoteCommandWithProfile(cmd string) string {
	return "for __f in /etc/profile \"$HOME/.bash_profile\" \"$HOME/.bash_login\" \"$HOME/.profile\" \"$HOME/.easydeploy_env\"; do [ -r \"$__f\" ] && . \"$__f\" >/dev/null 2>&1 || true; done\n" + cmd
}

// ExecuteRemoteCommandContext 在远端服务器执行命令（默认加载登录环境，支持实时流式回调与 Context 中断）
func (s *SSHClient) ExecuteRemoteCommandContext(ctx context.Context, command string, onLine func(string)) error {
	return s.ExecuteRemoteCommandWithOptions(ctx, command, true, onLine)
}

// ExecuteRemoteCommandWithOptions 在远端服务器执行命令，支持按需控制是否加载登录环境
func (s *SSHClient) ExecuteRemoteCommandWithOptions(ctx context.Context, command string, loadProfile bool, onLine func(string)) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("远端命令执行超时 (canceled): %w", err)
		}
		return fmt.Errorf("远端命令被中止 (canceled): %w", err)
	}
	trimmed := normalizeRemoteCommand(command)
	if trimmed == "" {
		return nil
	}
	s.log.Info("[远端] %s", trimmed)
	if onLine != nil {
		onLine("$ " + trimmed)
	}

	actualCmd := trimmed
	if loadProfile {
		actualCmd = wrapRemoteCommandWithProfile(trimmed)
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

	if err := session.Run(actualCmd); err != nil {
		wg.Wait()
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("远端命令执行超时 (canceled): %w", ctx.Err())
			}
			return fmt.Errorf("远端命令被中止 (canceled): %w", ctx.Err())
		}
		return fmt.Errorf("远端命令执行失败: %w", err)
	}

	wg.Wait()
	return nil
}

func (s *SSHClient) executeRemoteProbeQuiet(ctx context.Context, command string) error {
	if s == nil || s.client == nil {
		return fmt.Errorf("SSH 连接尚未初始化")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	session, err := s.client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()

	stopWatch := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
	})
	defer stopWatch()

	return session.Run(normalizeRemoteCommand(command))
}

// ExecuteRemoteCapture 静默执行远端轻量命令并采集标准输出（受 64KB 限制与 Context 中止约束）
func (s *SSHClient) ExecuteRemoteCapture(ctx context.Context, command string) (string, error) {
	if s == nil || s.client == nil {
		return "", fmt.Errorf("SSH 连接尚未初始化")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	session, err := s.client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	var outBuf bytes.Buffer
	var errBuf bytes.Buffer
	session.Stdout = &limitedWriter{buf: &outBuf, max: 64 * 1024}
	session.Stderr = &limitedWriter{buf: &errBuf, max: 16 * 1024}

	stopWatch := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
	})
	defer stopWatch()

	runErr := session.Run(normalizeRemoteCommand(command))
	if runErr != nil {
		errTxt := strings.TrimSpace(decodeConsoleBytes(errBuf.Bytes()))
		if errTxt != "" {
			return decodeConsoleBytes(outBuf.Bytes()), fmt.Errorf("%w: %s", runErr, errTxt)
		}
		return decodeConsoleBytes(outBuf.Bytes()), runErr
	}
	return decodeConsoleBytes(outBuf.Bytes()), nil
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.buf.Len() < w.max {
		remain := w.max - w.buf.Len()
		if len(p) <= remain {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:remain])
		}
	}
	return len(p), nil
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

// decodeConsoleBytes 编码兜底转码：合法 UTF-8 直接放行；非 UTF-8 字节在 Windows 下按 GBK (CP936) 解码
func decodeConsoleBytes(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if decoded, ok := decodeGBK(b); ok {
		return decoded
	}
	return string(b)
}
