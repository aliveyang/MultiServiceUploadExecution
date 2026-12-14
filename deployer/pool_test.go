package deployer

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

func TestSSHPoolReuseInvalidateAndIdleReap(t *testing.T) {
	srv := startMockSSHServer(t)
	serverCfg := config.ServerConfig{
		ID:       "pool-1",
		Name:     "池测试机",
		Host:     srv.host,
		Port:     srv.port,
		Username: "tester",
		AuthType: "password",
		Password: "secret",
	}

	pool := NewSSHPool(120 * time.Millisecond)
	defer pool.Close()

	var dialCount atomic.Int32
	pool.dialFn = func(ctx context.Context, s config.ServerConfig, log *logger.ServiceLogger) (*SSHClient, error) {
		dialCount.Add(1)
		return NewSSHClientContext(ctx, s, log)
	}

	// 1. 连续两次 Acquire 应复用同一连接（仅拨号 1 次）
	c1, err := pool.Acquire(context.Background(), serverCfg, nil)
	if err != nil {
		t.Fatalf("第一次 Acquire 失败: %v", err)
	}
	c2, err := pool.Acquire(context.Background(), serverCfg, nil)
	if err != nil {
		t.Fatalf("第二次 Acquire 失败: %v", err)
	}
	if dialCount.Load() != 1 {
		t.Fatalf("期望仅拨号 1 次实现复用，实际 %d 次", dialCount.Load())
	}
	if c1.Client != c2.Client {
		t.Fatalf("期望复用同一个底层 SSHClient")
	}
	if entries, leases := pool.Stats(); entries != 1 || leases != 2 {
		t.Fatalf("期望 entries=1, leases=2，实际 %d, %d", entries, leases)
	}

	c1.Release()
	c2.Release()
	if entries, leases := pool.Stats(); entries != 1 || leases != 0 {
		t.Fatalf("归还后期望 entries=1, leases=0，实际 %d, %d", entries, leases)
	}

	// 2. 等待空闲超过 idleTTL，自动回收
	time.Sleep(240 * time.Millisecond)
	if entries, _ := pool.Stats(); entries != 0 {
		t.Fatalf("空闲超时后期望连接已被回收，实际 entries=%d", entries)
	}

	// 3. 再次 Acquire 应重新拨号，且 Invalidate 后立即剔除
	c3, err := pool.Acquire(context.Background(), serverCfg, nil)
	if err != nil {
		t.Fatalf("回收后重新 Acquire 失败: %v", err)
	}
	if dialCount.Load() != 2 {
		t.Fatalf("期望回收后重新拨号（总计 2 次），实际 %d 次", dialCount.Load())
	}
	c3.Invalidate()
	if entries, leases := pool.Stats(); entries != 0 || leases != 0 {
		t.Fatalf("Invalidate 后期望 entries=0, leases=0，实际 %d, %d", entries, leases)
	}
}
