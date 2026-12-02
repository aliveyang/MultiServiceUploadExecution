//go:build windows

package tray

import (
	"os"
	"syscall"
	"unsafe"

	"multi-service-deploy/logger"
)

var (
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
	procGetStdHandle          = kernel32.NewProc("GetStdHandle")
	procAttachConsole         = kernel32.NewProc("AttachConsole")
)

const (
	stdOutputHandle     = ^uintptr(10) // STD_OUTPUT_HANDLE (-11)
	attachParentProcess = ^uintptr(0)  // ATTACH_PARENT_PROCESS (-1)
)

// HideStandaloneConsole 当用户直接双击控制台子系统构建的 exe 时隐藏自动弹出的黑框；
// 若程序在已有终端（如 cmd/pwsh）内启动或已是 GUI 子系统构建，则不做任何处理。
func HideStandaloneConsole() {
	var pids [2]uint32
	count, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if count == 1 {
		_, _, _ = procFreeConsole.Call()
	}
}

// AttachParentConsoleForCLI 当采用 GUI 子系统编译时，为 CLI 子命令（run/list/version/help）附加父终端以输出信息
func AttachParentConsoleForCLI() {
	hOut, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if hOut != 0 && hOut != ^uintptr(0) {
		return
	}
	ok, _, _ := procAttachConsole.Call(attachParentProcess)
	if ok == 0 {
		return
	}
	if outFile, err := os.OpenFile("CONOUT$", syscall.O_RDWR, 0); err == nil {
		os.Stdout = outFile
		os.Stderr = outFile
		logger.SetOutput(outFile)
	}
	if inFile, err := os.OpenFile("CONIN$", syscall.O_RDONLY, 0); err == nil {
		os.Stdin = inFile
	}
}
