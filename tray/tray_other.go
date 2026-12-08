//go:build !windows

package tray

import "context"

// Available 返回当前平台是否支持原生系统托盘
func Available() bool { return false }

// ShowError 非 Windows 平台占位实现
func ShowError(_, _ string) {}

// Notify 非 Windows 平台占位实现
func Notify(_, _ string, _ bool) {}

// HideStandaloneConsole 非 Windows 平台占位实现
func HideStandaloneConsole() {}

// AttachParentConsoleForCLI 非 Windows 平台占位实现
func AttachParentConsoleForCLI() {}

// Run 非 Windows 平台等待 ctx 取消后返回
func Run(ctx context.Context, _ Options) error {
	<-ctx.Done()
	return nil
}
