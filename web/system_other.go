//go:build !windows

package web

import (
	"os/exec"
	"runtime"
)

// OpenBrowser 跨平台自动打开默认浏览器
func OpenBrowser(url string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func hideCmdWindow(_ *exec.Cmd) {}
