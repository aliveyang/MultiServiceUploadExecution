//go:build !windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// EnvDeployLock 跨进程环境级部署文件锁（确保 Web 与无头 CLI 不会并发发布同一环境）
type EnvDeployLock struct {
	file *os.File
	path string
}

// AcquireEnvDeployLock 尝试非阻塞获取指定环境的独占部署文件锁
func AcquireEnvDeployLock(wsDir, envID string) (*EnvDeployLock, error) {
	wsDir = ResolveWorkspaceDir(wsDir)
	if !IsValidEnvID(envID) {
		return nil, fmt.Errorf("非法的环境标识 %q", envID)
	}
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		return nil, fmt.Errorf("创建工作空间目录失败: %w", err)
	}
	lockPath := filepath.Join(wsDir, envID+".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("打开环境锁文件失败: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("环境 %q 正由另一个进程（Web 或 CLI）执行发布，请等待完成后重试", envID)
	}
	return &EnvDeployLock{file: f, path: lockPath}, nil
}

// Release 释放跨进程环境部署锁
func (l *EnvDeployLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}
