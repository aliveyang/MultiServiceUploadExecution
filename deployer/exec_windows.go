//go:build windows

package deployer

import (
	"os/exec"
	"syscall"
)

func configureLocalCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
