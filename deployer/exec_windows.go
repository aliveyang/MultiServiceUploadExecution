//go:build windows

package deployer

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32DLL             = syscall.NewLazyDLL("kernel32.dll")
	procMultiByteToWideChar = kernel32DLL.NewProc("MultiByteToWideChar")
)

const codePageGBK = 936

func decodeGBK(b []byte) (string, bool) {
	if len(b) == 0 {
		return "", true
	}
	n, _, _ := procMultiByteToWideChar.Call(
		codePageGBK,
		0,
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		0,
		0,
	)
	if n == 0 {
		return "", false
	}
	utf16Buf := make([]uint16, n)
	written, _, _ := procMultiByteToWideChar.Call(
		codePageGBK,
		0,
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		uintptr(unsafe.Pointer(&utf16Buf[0])),
		n,
	)
	runtime.KeepAlive(b)
	runtime.KeepAlive(utf16Buf)
	if written == 0 || written > n {
		return "", false
	}
	return string(utf16.Decode(utf16Buf[:written])), true
}

func configureLocalCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		killTree := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
		killTree.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = killTree.Run()
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return nil
	}
}
