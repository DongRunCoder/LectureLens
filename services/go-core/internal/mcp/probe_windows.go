package mcp

import (
	"os/exec"
	"syscall"
)

func configureProbeCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
