package deployer

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"multi-service-deploy/config"
)

// RunHealthCheck 执行发布后健康检查（支持通过 SSH 隧道探测目标机本地端口或 HTTP 接口）
func RunHealthCheck(ctx context.Context, sshClient *SSHClient, server config.ServerConfig, step config.StepConfig, onLine func(string)) error {
	timeoutSec := step.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 60
	}
	intervalSec := step.IntervalSec
	if intervalSec <= 0 {
		intervalSec = 2
	}

	mode := strings.ToLower(strings.TrimSpace(step.CheckMode))
	if mode == "" {
		if strings.TrimSpace(step.CheckURL) != "" {
			mode = "http"
		} else {
			mode = "tcp"
		}
	}

	emit := func(msg string) {
		if onLine != nil {
			onLine(msg)
		}
	}

	deadline := time.Now().Add(time.Duration(timeoutSec) * time.Second)
	checkCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var targetDesc string
	if mode == "http" {
		targetDesc = strings.TrimSpace(step.CheckURL)
		if targetDesc == "" {
			return fmt.Errorf("HTTP 健康检查未填写检查地址 (checkURL)")
		}
		u, err := url.Parse(targetDesc)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
			return fmt.Errorf("HTTP 健康检查地址格式无效: %q", targetDesc)
		}
	} else {
		if step.CheckPort <= 0 || step.CheckPort > 65535 {
			return fmt.Errorf("TCP 端口探测未填写有效端口号 (checkPort=%d)", step.CheckPort)
		}
		probeHost := "127.0.0.1"
		if sshClient == nil && strings.TrimSpace(server.Host) != "" {
			probeHost = server.Host
		}
		targetDesc = net.JoinHostPort(probeHost, fmt.Sprintf("%d", step.CheckPort))
	}

	emit(fmt.Sprintf("开始健康检查（%s -> %s，超时 %ds，间隔 %ds）...", strings.ToUpper(mode), targetDesc, timeoutSec, intervalSec))

	attempt := 0
	var lastErr error
	var lastChannel string
	for {
		attempt++
		if err := checkCtx.Err(); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("健康检查被中止: %w", ctx.Err())
			}
			if lastErr != nil {
				return fmt.Errorf("健康检查超时 (%ds): 最后一次失败原因: %w", timeoutSec, lastErr)
			}
			return fmt.Errorf("健康检查超时 (%ds): %w", timeoutSec, err)
		}

		var err error
		var chName string
		if mode == "http" {
			chName, err = probeHTTP(checkCtx, sshClient, server, targetDesc)
		} else {
			chName, err = probeTCP(checkCtx, sshClient, server, step.CheckPort)
		}
		if err == nil {
			if chName != "" && chName != lastChannel {
				lastChannel = chName
				if chName != "SSH隧道" && chName != "直连" {
					emit(fmt.Sprintf("已自动切换健康检查探测通道：%s", chName))
				}
			}
			if chName != "" {
				emit(fmt.Sprintf("健康检查通过（%s，第 %d 次探测成功）", chName, attempt))
			} else {
				emit(fmt.Sprintf("健康检查通过（第 %d 次探测成功）", attempt))
			}
			return nil
		}
		lastErr = err
		if attempt == 1 || attempt%3 == 0 {
			emit(fmt.Sprintf("第 %d 次探测未就绪：%v（等待 %ds 后重试）", attempt, err, intervalSec))
		}

		timer := time.NewTimer(time.Duration(intervalSec) * time.Second)
		select {
		case <-checkCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func isTunnelFallbackReason(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "prohibited") ||
		strings.Contains(msg, "rejected") ||
		strings.Contains(msg, "open failed") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "administratively")
}

func isLoopbackTargetHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	return h == "127.0.0.1" || h == "localhost" || h == "0.0.0.0" || h == "::1"
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

var directHealthDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	return d.DialContext(ctx, network, addr)
}

func probeTCP(ctx context.Context, sshClient *SSHClient, server config.ServerConfig, port int) (string, error) {
	if sshClient != nil {
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := dialWithContext(dialCtx, func() (net.Conn, error) {
			return sshClient.Dial("tcp", addr)
		})
		cancel()
		if err == nil {
			_ = conn.Close()
			return "SSH隧道", nil
		}
		tunnelErr := err
		if isTunnelFallbackReason(tunnelErr) {
			var directErr error
			if host := strings.TrimSpace(server.Host); host != "" && !isLoopbackTargetHost(host) {
				directAddr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
				dConn, dErr := directHealthDialContext(ctx, "tcp", directAddr)
				if dErr == nil {
					_ = dConn.Close()
					return fmt.Sprintf("直连兜底(%s)", directAddr), nil
				}
				directErr = dErr
			}
			// 若隧道被禁用且直连不通，通过远端轻量命令探测本地端口
			probeCmd := fmt.Sprintf(
				`(exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null || nc -z -w 3 127.0.0.1 %d 2>/dev/null || ss -ltn 2>/dev/null | grep -Eq '[:.]%d([[:space:]]|$)'`,
				port, port, port,
			)
			probeCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pErr := sshClient.executeRemoteProbeQuiet(probeCtx, probeCmd)
			pCancel()
			if pErr == nil {
				return "远端命令兜底", nil
			}
			if directErr != nil {
				return "SSH隧道+兜底", fmt.Errorf("SSH隧道失败(%v)，直连失败(%v)，远端探测失败(%v)", tunnelErr, directErr, pErr)
			}
			return "SSH隧道+远端兜底", fmt.Errorf("SSH隧道失败(%v)，远端探测失败(%v)", tunnelErr, pErr)
		}
		return "SSH隧道", tunnelErr
	}

	addr := net.JoinHostPort(server.Host, fmt.Sprintf("%d", port))
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "直连", err
	}
	_ = conn.Close()
	return "直连", nil
}

func doHTTPGetOnce(ctx context.Context, dialCtxFn func(context.Context, string, string) (net.Conn, error), rawURL string) error {
	transport := &http.Transport{
		DisableKeepAlives: true,
	}
	if dialCtxFn != nil {
		transport.DialContext = dialCtxFn
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP 状态码 %d", resp.StatusCode)
	}
	return nil
}

func probeHTTP(ctx context.Context, sshClient *SSHClient, server config.ServerConfig, rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("URL 格式无效: %w", err)
	}

	host := strings.ToLower(parsed.Hostname())
	// 当目标地址指向远端本机且存在 SSH 连接时，优先经由 SSH 隧道发起探测
	if sshClient != nil && isLoopbackTargetHost(host) {
		tunnelDial := func(dCtx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "0.0.0.0:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
			}
			dialCtx, cancel := context.WithTimeout(dCtx, 5*time.Second)
			defer cancel()
			return dialWithContext(dialCtx, func() (net.Conn, error) {
				return sshClient.Dial(network, addr)
			})
		}
		tunnelErr := doHTTPGetOnce(ctx, tunnelDial, rawURL)
		if tunnelErr == nil {
			return "SSH隧道", nil
		}
		if isTunnelFallbackReason(tunnelErr) {
			var directErr error
			if srvHost := strings.TrimSpace(server.Host); srvHost != "" && !isLoopbackTargetHost(srvHost) {
				altURL := *parsed
				if port := parsed.Port(); port != "" {
					altURL.Host = net.JoinHostPort(srvHost, port)
				} else {
					altURL.Host = srvHost
				}
				if dErr := doHTTPGetOnce(ctx, directHealthDialContext, altURL.String()); dErr == nil {
					return fmt.Sprintf("直连兜底(%s)", altURL.Host), nil
				} else {
					directErr = dErr
				}
			}
			quotedURL := shellSingleQuote(rawURL)
			probeCmd := fmt.Sprintf(
				`curl -fsS --max-time 5 %s >/dev/null 2>&1 || wget -qO- -T 5 %s >/dev/null 2>&1`,
				quotedURL, quotedURL,
			)
			probeCtx, pCancel := context.WithTimeout(ctx, 6*time.Second)
			pErr := sshClient.executeRemoteProbeQuiet(probeCtx, probeCmd)
			pCancel()
			if pErr == nil {
				return "远端curl兜底", nil
			}
			if directErr != nil {
				return "SSH隧道+兜底", fmt.Errorf("SSH隧道失败(%v)，直连失败(%v)，远端curl失败(%v)", tunnelErr, directErr, pErr)
			}
			return "SSH隧道+远端兜底", fmt.Errorf("SSH隧道失败(%v)，远端curl失败(%v)", tunnelErr, pErr)
		}
		return "SSH隧道", tunnelErr
	}

	var directDial func(context.Context, string, string) (net.Conn, error)
	if host == "0.0.0.0" {
		d := net.Dialer{Timeout: 5 * time.Second}
		directDial = func(dCtx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "0.0.0.0:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
			}
			return d.DialContext(dCtx, network, addr)
		}
	}
	return "直连", doHTTPGetOnce(ctx, directDial, rawURL)
}

func dialWithContext(ctx context.Context, dialFn func() (net.Conn, error)) (net.Conn, error) {
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res)
	go func() {
		c, err := dialFn()
		select {
		case ch <- res{c: c, err: err}:
		case <-ctx.Done():
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if ctx.Err() != nil && r.c != nil {
			_ = r.c.Close()
			return nil, ctx.Err()
		}
		return r.c, r.err
	}
}
