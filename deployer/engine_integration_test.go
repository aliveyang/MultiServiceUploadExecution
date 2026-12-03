package deployer

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"multi-service-deploy/config"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type mockSSHServer struct {
	addr        string
	host        string
	port        int
	rootDir     string
	fingerprint string
	mu          sync.Mutex
	cmds        []string
	listener    net.Listener
	failCmd     string
}

func startMockSSHServer(t *testing.T) *mockSSHServer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}

	rootDir := t.TempDir()
	srv := &mockSSHServer{
		rootDir:     rootDir,
		fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("unauthorized")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv.listener = ln
	srv.addr = ln.Addr().String()
	host, portStr, _ := net.SplitHostPort(srv.addr)
	srv.host = host
	srv.port, _ = strconv.Atoi(portStr)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(conn, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func (m *mockSSHServer) handleConn(nConn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(nConn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		switch newChan.ChannelType() {
		case "session":
			ch, requests, err := newChan.Accept()
			if err != nil {
				continue
			}
			go m.handleSession(ch, requests)
		case "direct-tcpip":
			// 支持 SSH 隧道端口与 HTTP 健康检查探测
			var payload struct {
				DestHost string
				DestPort uint32
				OrigHost string
				OrigPort uint32
			}
			if err := ssh.Unmarshal(newChan.ExtraData(), &payload); err != nil {
				_ = newChan.Reject(ssh.Prohibited, err.Error())
				continue
			}
			target := net.JoinHostPort(payload.DestHost, fmt.Sprintf("%d", payload.DestPort))
			dConn, err := net.DialTimeout("tcp", target, 2*time.Second)
			if err != nil {
				_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, reqs, err := newChan.Accept()
			if err != nil {
				_ = dConn.Close()
				continue
			}
			go ssh.DiscardRequests(reqs)
			go func() { defer ch.Close(); defer dConn.Close(); _, _ = io.Copy(ch, dConn) }()
			go func() { defer ch.Close(); defer dConn.Close(); _, _ = io.Copy(dConn, ch) }()
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func (m *mockSSHServer) handleSession(ch ssh.Channel, requests <-chan *ssh.Request) {
	for req := range requests {
		switch req.Type {
		case "exec":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				continue
			}
			cmdLen := binary.BigEndian.Uint32(req.Payload[:4])
			cmd := string(req.Payload[4 : 4+cmdLen])
			_ = req.Reply(true, nil)

			m.mu.Lock()
			m.cmds = append(m.cmds, cmd)
			failCmd := m.failCmd
			m.mu.Unlock()

			exitCode := uint32(0)
			if failCmd != "" && strings.Contains(cmd, failCmd) {
				_, _ = io.WriteString(ch.Stderr(), "simulated failure\n")
				exitCode = 1
			} else {
				_, _ = io.WriteString(ch, "exec ok: "+cmd+"\n")
			}
			status := make([]byte, 4)
			binary.BigEndian.PutUint32(status, exitCode)
			_, _ = ch.SendRequest("exit-status", false, status)
			_ = ch.Close()
			return
		case "subsystem":
			if len(req.Payload) >= 4 {
				sLen := binary.BigEndian.Uint32(req.Payload[:4])
				sub := string(req.Payload[4 : 4+sLen])
				if sub == "sftp" {
					_ = req.Reply(true, nil)
					sftpSrv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(m.rootDir))
					if err == nil {
						_ = sftpSrv.Serve()
						_ = sftpSrv.Close()
					}
					return
				}
			}
			_ = req.Reply(false, nil)
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func TestEndToEndEngineWithMockSSH(t *testing.T) {
	mock := startMockSSHServer(t)
	mock2 := startMockSSHServer(t)

	// 启动一个临时 HTTP 健康检查服务（经由 SSH direct-tcpip 隧道探测 127.0.0.1:port）
	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("UP"))
	}))
	defer healthSrv.Close()
	_, hPortStr, _ := net.SplitHostPort(strings.TrimPrefix(healthSrv.URL, "http://"))
	hPort, _ := strconv.Atoi(hPortStr)

	// 测试连通性与指纹返回
	srvCfg := config.ServerConfig{
		ID:       "srv-1",
		Name:     "Mock测试机1",
		Host:     mock.host,
		Port:     mock.port,
		Username: "tester",
		AuthType: "password",
		Password: "secret",
	}
	lat, fp, err := TestSSHConnectivity(context.Background(), srvCfg, nil)
	if err != nil {
		t.Fatalf("TestSSHConnectivity failed: %v", err)
	}
	if lat < 0 || fp != mock.fingerprint {
		t.Fatalf("unexpected probe result: latency=%d fp=%q want=%q", lat, fp, mock.fingerprint)
	}
	srvCfg.HostKeyFingerprint = fp

	// 准备本地项目与预置远端旧包用于测试通配符与自动备份
	workDir := t.TempDir()
	targetDir := filepath.Join(workDir, "target")
	_ = os.MkdirAll(targetDir, 0755)
	jarPath := filepath.Join(targetDir, "demo-app-1.0.jar")
	_ = os.WriteFile(jarPath, []byte("fake-jar-content-123456"), 0644)

	remoteDir := "opt/demo"
	_ = os.MkdirAll(filepath.Join(mock.rootDir, "opt", "demo"), 0755)
	_ = os.WriteFile(filepath.Join(mock.rootDir, "opt", "demo", "demo-app-1.0.jar"), []byte("old-jar"), 0644)

	srv2 := config.ServerConfig{
		ID: "srv-2", Name: "Mock测试机2", Host: mock2.host, Port: mock2.port,
		Username: "tester", AuthType: "password", Password: "secret", HostKeyFingerprint: mock2.fingerprint,
	}

	var gotProgress atomic.Bool

	task := config.TaskConfig{
		ID:        "task-app",
		Name:      "demo-app",
		Category:  config.CategoryJava,
		WorkDir:   workDir,
		ServerIDs: []string{"srv-1", "srv-2"},
		Steps: []config.StepConfig{
			{ID: "st-local", Type: config.StepLocalCmd, Name: "本地校验", Command: "echo building-app"},
			{ID: "st-upload", Type: config.StepUpload, Name: "上传JAR", LocalPath: "target/*.jar", RemotePath: remoteDir + "/", BackupRemote: true},
			{ID: "st-remote", Type: config.StepRemoteCmd, Name: "重启应用", Command: "restart-demo-app"},
			{ID: "st-health", Type: config.StepHealthCheck, Name: "健康检查", CheckMode: "http", CheckURL: fmt.Sprintf("http://127.0.0.1:%d/health", hPort), TimeoutSec: 5, IntervalSec: 1},
		},
	}

	var mu sync.Mutex
	events := make([]string, 0)
	plan := &RunPlan{
		RunID:      "run-001",
		EnvID:      "test",
		EnvName:    "测试环境",
		MaxWorkers: 2,
		Stages: [][]PlanTask{
			{{Task: task, Servers: []config.ServerConfig{srvCfg, srv2}}},
		},
		OnEvent: func(ev RunEvent) {
			mu.Lock()
			events = append(events, ev.Type)
			mu.Unlock()
			if ev.Type == EventStepProgress {
				gotProgress.Store(true)
			}
		},
	}

	rec, err := ExecutePlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("ExecutePlan failed: %v", err)
	}
	if rec.Status != StatusSuccess || rec.TotalNodes != 3 || rec.SuccessNodes != 3 || rec.FailedNodes != 0 {
		t.Fatalf("expected 3 nodes (1 local + 2 servers) all ok, got status=%s total=%d ok=%d fail=%d", rec.Status, rec.TotalNodes, rec.SuccessNodes, rec.FailedNodes)
	}
	if !gotProgress.Load() {
		t.Error("expected upload step to emit progress events")
	}

	// 验证旧包已自动生成 .bak.* 备份
	entries, _ := os.ReadDir(filepath.Join(mock.rootDir, "opt", "demo"))
	hasBak := false
	for _, e := range entries {
		if strings.Contains(e.Name(), "demo-app-1.0.jar.bak.") {
			hasBak = true
		}
	}
	if !hasBak {
		t.Errorf("expected backup .bak.* file in remote dir, got entries: %v", entries)
	}

	// 验证远端命令和事件序列完整
	if len(events) == 0 || events[0] != EventRunStarted || events[len(events)-1] != EventRunFinished {
		t.Fatalf("unexpected event boundary: %v", events)
	}
}

func TestStageCircuitBreakerFallbackAndRetry(t *testing.T) {
	mock := startMockSSHServer(t)
	mock.failCmd = "will-fail"

	srv1 := config.ServerConfig{
		ID: "srv-1", Name: "节点1", Host: mock.host, Port: mock.port,
		Username: "tester", AuthType: "password", Password: "secret", HostKeyFingerprint: mock.fingerprint,
	}

	t1 := config.TaskConfig{
		ID: "t1", Name: "阶段1任务", ServerIDs: []string{"srv-1"},
		Steps: []config.StepConfig{
			{ID: "s1", Type: config.StepRemoteCmd, Name: "执行失败", Command: "will-fail", OnFailCommand: "rollback-fallback"},
		},
	}
	t2 := config.TaskConfig{
		ID: "t2", Name: "阶段2任务", ServerIDs: []string{"srv-1"},
		Steps: []config.StepConfig{
			{ID: "s2", Type: config.StepRemoteCmd, Name: "不应运行", Command: "stage2-cmd"},
		},
	}

	plan := &RunPlan{
		RunID:      "run-fail",
		EnvID:      "test",
		EnvName:    "测试",
		MaxWorkers: 2,
		Stages: [][]PlanTask{
			{{Task: t1, Servers: []config.ServerConfig{srv1}}},
			{{Task: t2, Servers: []config.ServerConfig{srv1}}},
		},
	}
	rec, err := ExecutePlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("ExecutePlan error: %v", err)
	}
	if rec.Status != StatusFailed || rec.FailedNodes != 1 {
		t.Fatalf("expected failed status with 1 failed node, got %s (%d)", rec.Status, rec.FailedNodes)
	}
	if rec.Nodes[1].Status != StatusSkipped {
		t.Fatalf("expected stage 2 node to be skipped by circuit breaker, got %s", rec.Nodes[1].Status)
	}

	// 确认兜底命令已被执行，阶段2命令未执行
	mock.mu.Lock()
	joined := strings.Join(mock.cmds, "|")
	mock.mu.Unlock()
	if !strings.Contains(joined, "rollback-fallback") || strings.Contains(joined, "stage2-cmd") {
		t.Fatalf("unexpected executed remote cmds: %s", joined)
	}

	// 解除故障后测试 BuildRetryPlan 仅重试失败节点
	mock.mu.Lock()
	mock.failCmd = ""
	mock.mu.Unlock()

	envCfg := &config.EnvConfig{
		Version: config.CurrentConfigVersion,
		Meta:    config.EnvMeta{Name: "测试", Level: config.EnvLevelTest},
		Servers: []config.ServerConfig{srv1},
		Tasks:   []config.TaskConfig{t1, t2},
	}
	retryPlan, err := BuildRetryPlan(envCfg, rec, 2)
	if err != nil {
		t.Fatalf("BuildRetryPlan failed: %v", err)
	}
	retryRec, err := ExecutePlan(context.Background(), retryPlan)
	if err != nil {
		t.Fatalf("retry ExecutePlan failed: %v", err)
	}
	if retryRec.Status != StatusSuccess || retryRec.TotalNodes != 1 || retryRec.SuccessNodes != 1 {
		t.Fatalf("expected retry to run only the 1 failed node and succeed, got %+v", retryRec)
	}
}

func TestSFTPSingleFileCleanAndBackup(t *testing.T) {
	mock := startMockSSHServer(t)
	srvCfg := config.ServerConfig{
		ID: "srv-1", Name: "Mock", Host: mock.host, Port: mock.port,
		Username: "tester", AuthType: "password", Password: "secret", HostKeyFingerprint: mock.fingerprint,
	}

	client, err := NewSSHClientContext(context.Background(), srvCfg, nil)
	if err != nil {
		t.Fatalf("NewSSHClientContext failed: %v", err)
	}
	defer client.Close()

	uploader, err := NewSFTPUploader(client, nil)
	if err != nil {
		t.Fatalf("NewSFTPUploader failed: %v", err)
	}
	defer uploader.Close()

	workDir := t.TempDir()
	localFile := filepath.Join(workDir, "app.jar")
	if err := os.WriteFile(localFile, []byte("new-jar-bytes"), 0644); err != nil {
		t.Fatal(err)
	}

	remoteSub := filepath.Join(mock.rootDir, "opt", "single")
	_ = os.MkdirAll(remoteSub, 0755)
	_ = os.WriteFile(filepath.Join(remoteSub, "app.jar"), []byte("old-jar-bytes"), 0644)

	_, err = uploader.UploadStepContext(context.Background(), UploadStepOptions{
		LocalPath:    localFile,
		RemotePath:   "opt/single/app.jar",
		CleanRemote:  true,
		BackupRemote: true,
	})
	if err != nil {
		t.Fatalf("UploadStepContext failed: %v", err)
	}

	entries, _ := os.ReadDir(remoteSub)
	hasBak := false
	for _, e := range entries {
		if strings.Contains(e.Name(), "app.jar.bak.") {
			hasBak = true
		}
	}
	if !hasBak {
		t.Fatalf("expected .bak.* backup file when single-file CleanRemote+BackupRemote are both enabled, got %v", entries)
	}
	got, err := os.ReadFile(filepath.Join(remoteSub, "app.jar"))
	if err != nil || string(got) != "new-jar-bytes" {
		t.Fatalf("expected updated remote file content, got %q (err=%v)", string(got), err)
	}
}

func TestBuildRetryPlanPreservesStagesAndOverrides(t *testing.T) {
	cfg := &config.EnvConfig{
		Meta: config.EnvMeta{Name: "测试"},
		Servers: []config.ServerConfig{
			{ID: "srv-1", Name: "机1", Host: "10.0.0.1", Username: "root", Password: "p"},
			{ID: "srv-override", Name: "临时机", Host: "10.0.0.2", Username: "root", Password: "p"},
		},
		Tasks: []config.TaskConfig{
			{ID: "t1", Name: "任务1", ServerIDs: []string{"srv-1"}},
			{ID: "t2", Name: "任务2", ServerIDs: []string{"srv-1"}},
		},
	}

	prev := &RunRecord{
		EnvID: "test",
		Nodes: []NodeRecord{
			{NodeKey: "t1@srv-override", TaskID: "t1", ServerID: "srv-override", StageIndex: 0, Status: StatusFailed},
			{NodeKey: "t1@srv-1", TaskID: "t1", ServerID: "srv-1", StageIndex: 0, Status: StatusOK},
			{NodeKey: "t2@srv-1", TaskID: "t2", ServerID: "srv-1", StageIndex: 1, Status: StatusCanceled},
		},
	}

	plan, err := BuildRetryPlan(cfg, prev, 4)
	if err != nil {
		t.Fatalf("BuildRetryPlan failed: %v", err)
	}
	if len(plan.Stages) != 2 {
		t.Fatalf("expected 2 preserved stages, got %d", len(plan.Stages))
	}
	if plan.Stages[0][0].Task.ID != "t1" || len(plan.Stages[0][0].Servers) != 1 || plan.Stages[0][0].Servers[0].ID != "srv-override" {
		t.Fatalf("expected stage 0 to keep override server srv-override, got %+v", plan.Stages[0][0])
	}
	if plan.Stages[1][0].Task.ID != "t2" || len(plan.Stages[1][0].Servers) != 1 || plan.Stages[1][0].Servers[0].ID != "srv-1" {
		t.Fatalf("expected stage 1 to preserve t2 on srv-1, got %+v", plan.Stages[1][0])
	}
}
