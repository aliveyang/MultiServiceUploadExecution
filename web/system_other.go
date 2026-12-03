//go:build !windows

package web

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// OpenBrowser 跨平台自动打开默认浏览器
func OpenBrowser(url string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

func pickNativeSystemPathPlatform(ctx context.Context, mode string, onDone func()) (string, error) {
	if onDone != nil {
		defer onDone()
	}
	if runtime.GOOS == "darwin" {
		var appleScript string
		if mode == "file" {
			appleScript = `POSIX path of (choose file with prompt "请选择要上传的本地文件")`
		} else {
			appleScript = `POSIX path of (choose folder with prompt "请选择要上传的本地目录")`
		}
		cmd := exec.CommandContext(ctx, "osascript", "-e", appleScript)
		out, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			// 用户点击取消时 osascript 会返回非零退出码
			return "", nil
		}
		return strings.TrimSpace(string(out)), nil
	}

	// Linux: 优先尝试 zenity，若未安装则回退尝试 kdialog
	var zenityCmd *exec.Cmd
	if mode == "file" {
		zenityCmd = exec.CommandContext(ctx, "zenity", "--file-selection", "--title=请选择要上传的本地文件")
	} else {
		zenityCmd = exec.CommandContext(ctx, "zenity", "--file-selection", "--directory", "--title=请选择要上传的本地目录")
	}
	out, err := zenityCmd.Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		var kdCmd *exec.Cmd
		if mode == "file" {
			kdCmd = exec.CommandContext(ctx, "kdialog", "--getopenfilename", ".")
		} else {
			kdCmd = exec.CommandContext(ctx, "kdialog", "--getexistingdirectory", ".")
		}
		kOut, kErr := kdCmd.Output()
		if kErr == nil {
			return strings.TrimSpace(string(kOut)), nil
		}
		if errors.As(kErr, &exitErr) && exitErr.ExitCode() == 1 {
			return "", nil
		}
		return "", fmt.Errorf("native file dialog requires 'zenity' or 'kdialog' on Linux: %w", kErr)
	}
	return "", fmt.Errorf("native file dialog requires 'zenity' or desktop environment on Linux: %w", err)
}
