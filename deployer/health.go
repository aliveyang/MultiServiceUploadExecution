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
		if mode == "http" {
			err = probeHTTP(checkCtx, sshClient, targetDesc)
		} else {
			err = probeTCP(checkCtx, sshClient, server, step.CheckPort)
		}

		if err == nil {
			emit(fmt.Sprintf("健康检查通过（第 %d 次探测成功）", attempt))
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

func probeTCP(ctx context.Context, sshClient *SSHClient, server config.ServerConfig, port int) error {
	if sshClient != nil {
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		conn, err := dialWithContext(dialCtx, func() (net.Conn, error) {
			return sshClient.Dial("tcp", addr)
		})
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}

	addr := net.JoinHostPort(server.Host, fmt.Sprintf("%d", port))
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

func probeHTTP(ctx context.Context, sshClient *SSHClient, rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("URL 格式无效: %w", err)
	}

	transport := &http.Transport{
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	host := strings.ToLower(parsed.Hostname())
	// 当目标地址指向远端本机且存在 SSH 连接时，自动经由 SSH 隧道发起探测；直连模式亦将 0.0.0.0 归一为 127.0.0.1
	if sshClient != nil && (host == "127.0.0.1" || host == "localhost" || host == "0.0.0.0" || host == "::1") {
		transport.DialContext = func(dCtx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "0.0.0.0:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
			}
			dialCtx, cancel := context.WithTimeout(dCtx, 5*time.Second)
			defer cancel()
			return dialWithContext(dialCtx, func() (net.Conn, error) {
				return sshClient.Dial(network, addr)
			})
		}
	} else if host == "0.0.0.0" {
		d := net.Dialer{Timeout: 5 * time.Second}
		transport.DialContext = func(dCtx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "0.0.0.0:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
			}
			return d.DialContext(dCtx, network, addr)
		}
	}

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
		return r.c, r.err
	}
}
