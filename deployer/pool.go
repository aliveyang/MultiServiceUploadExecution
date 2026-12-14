package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

const defaultSSHPoolIdleTTL = 90 * time.Second

type sshPoolEntry struct {
	key      string
	client   *SSHClient
	refCount int
	lastUsed time.Time
	evicted  bool
}

// PooledSSHConn 从 SSHPool 借出的连接租约，使用完毕必须调用 Release
type PooledSSHConn struct {
	pool     *SSHPool
	entry    *sshPoolEntry
	Client   *SSHClient
	released bool
	mu       sync.Mutex
}

// Release 归还连接租约（幂等）；若无池降级直连则直接关闭底层连接
func (c *PooledSSHConn) Release() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.released {
		c.mu.Unlock()
		return
	}
	c.released = true
	pool := c.pool
	entry := c.entry
	rawClient := c.Client
	if pool == nil {
		c.Client = nil
	}
	c.mu.Unlock()
	if pool == nil {
		if rawClient != nil {
			_ = rawClient.Close()
		}
		return
	}
	pool.release(entry, false)
}

// Invalidate 标记底层连接已失效并从池中摘除（幂等），租约归零后关闭连接
func (c *PooledSSHConn) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.released {
		c.mu.Unlock()
		return
	}
	c.released = true
	pool := c.pool
	entry := c.entry
	rawClient := c.Client
	if pool == nil {
		c.Client = nil
	}
	c.mu.Unlock()
	if pool == nil {
		if rawClient != nil {
			_ = rawClient.Close()
		}
		return
	}
	pool.release(entry, true)
}

// SSHPool 租约式 SSH 连接复用池（支持跳板机链识别、断线自愈、空闲自动回收与优雅关闭）
type SSHPool struct {
	mu      sync.Mutex
	idleTTL time.Duration
	entries map[string]*sshPoolEntry
	closed  bool
	stopCh  chan struct{}
	dialFn  func(ctx context.Context, srv config.ServerConfig, log *logger.ServiceLogger) (*SSHClient, error)
}

// NewSSHPool 创建 SSH 连接复用池并启动后台空闲回收协程
func NewSSHPool(idleTTL time.Duration) *SSHPool {
	if idleTTL <= 0 {
		idleTTL = defaultSSHPoolIdleTTL
	}
	p := &SSHPool{
		idleTTL: idleTTL,
		entries: make(map[string]*sshPoolEntry),
		stopCh:  make(chan struct{}),
		dialFn:  NewSSHClientContext,
	}
	go p.reapLoop()
	return p
}

func sshPoolKey(srv config.ServerConfig) string {
	var b strings.Builder
	cur := &srv
	for depth := 0; cur != nil && depth < 5; depth++ {
		if depth > 0 {
			b.WriteString("->")
		}
		pwHash := sha256.Sum256([]byte(cur.Password))
		ppHash := sha256.Sum256([]byte(cur.Passphrase))
		fmt.Fprintf(&b, "%s:%d|%s|%s|%x|%s|%x|%s",
			strings.TrimSpace(cur.Host),
			cur.Port,
			strings.TrimSpace(cur.Username),
			strings.TrimSpace(cur.AuthType),
			pwHash[:8],
			strings.TrimSpace(cur.PrivateKeyPath),
			ppHash[:8],
			strings.TrimSpace(cur.HostKeyFingerprint),
		)
		cur = cur.JumpServer
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:16])
}

// Acquire 从池中借出一个可用 SSH 连接；若不存在或已断开则锁外重建并纳入复用池
func (p *SSHPool) Acquire(ctx context.Context, srv config.ServerConfig, log *logger.ServiceLogger) (*PooledSSHConn, error) {
	if p == nil {
		c, err := NewSSHClientContext(ctx, srv, log)
		if err != nil {
			return nil, err
		}
		return &PooledSSHConn{Client: c}, nil
	}
	key := sshPoolKey(srv)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, fmt.Errorf("SSH 连接池已关闭")
	}
	if ent, ok := p.entries[key]; ok {
		if ent.client != nil && ent.client.IsAlive() {
			ent.refCount++
			ent.lastUsed = time.Now()
			p.mu.Unlock()
			return &PooledSSHConn{pool: p, entry: ent, Client: ent.client}, nil
		}
		// 底层连接已失活，摘除旧条目
		delete(p.entries, key)
		ent.evicted = true
		if ent.refCount == 0 && ent.client != nil {
			oldClient := ent.client
			p.mu.Unlock()
			_ = oldClient.Close()
		} else {
			p.mu.Unlock()
		}
	} else {
		p.mu.Unlock()
	}

	// 锁外建连，防止慢握手阻塞其他主机
	dial := p.dialFn
	if dial == nil {
		dial = NewSSHClientContext
	}
	client, err := dial(ctx, srv, log)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return nil, fmt.Errorf("SSH 连接池已关闭")
	}
	// 若并发期间已有另一协程建成同一 Key 的健康连接，复用前者并关闭多余连接
	if existing, ok := p.entries[key]; ok && existing.client != nil && existing.client.IsAlive() {
		existing.refCount++
		existing.lastUsed = time.Now()
		p.mu.Unlock()
		_ = client.Close()
		return &PooledSSHConn{pool: p, entry: existing, Client: existing.client}, nil
	}
	ent := &sshPoolEntry{
		key:      key,
		client:   client,
		refCount: 1,
		lastUsed: time.Now(),
	}
	p.entries[key] = ent
	p.mu.Unlock()
	return &PooledSSHConn{pool: p, entry: ent, Client: client}, nil
}

func (p *SSHPool) release(ent *sshPoolEntry, invalidate bool) {
	if ent == nil {
		return
	}
	var toClose *SSHClient
	p.mu.Lock()
	if ent.refCount > 0 {
		ent.refCount--
	}
	ent.lastUsed = time.Now()
	if invalidate {
		ent.evicted = true
		if cur, ok := p.entries[ent.key]; ok && cur == ent {
			delete(p.entries, ent.key)
		}
	}
	if (ent.evicted || p.closed) && ent.refCount == 0 {
		toClose = ent.client
		ent.client = nil
	}
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

func (p *SSHPool) reapLoop() {
	interval := p.idleTTL / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.reapIdle()
		}
	}
}

func (p *SSHPool) reapIdle() {
	now := time.Now()
	var expired []*SSHClient
	p.mu.Lock()
	for k, ent := range p.entries {
		if ent.refCount == 0 && now.Sub(ent.lastUsed) >= p.idleTTL {
			delete(p.entries, k)
			ent.evicted = true
			if ent.client != nil {
				expired = append(expired, ent.client)
				ent.client = nil
			}
		}
	}
	p.mu.Unlock()
	for _, c := range expired {
		_ = c.Close()
	}
}

// Stats 返回当前连接池活跃条目数与总租约数（用于诊断与测试）
func (p *SSHPool) Stats() (entries int, activeLeases int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ent := range p.entries {
		entries++
		activeLeases += ent.refCount
	}
	return entries, activeLeases
}

// Close 关闭连接池并释放所有空闲连接
func (p *SSHPool) Close() {
	if p == nil {
		return
	}
	var toClose []*SSHClient
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.stopCh)
	for k, ent := range p.entries {
		delete(p.entries, k)
		ent.evicted = true
		if ent.refCount == 0 && ent.client != nil {
			toClose = append(toClose, ent.client)
			ent.client = nil
		}
	}
	p.mu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
}
