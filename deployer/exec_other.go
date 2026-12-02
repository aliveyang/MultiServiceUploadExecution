//go:build !windows

package deployer

import "os/exec"

func configureLocalCmd(_ *exec.Cmd) {}
