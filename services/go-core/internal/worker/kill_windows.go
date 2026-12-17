//go:build windows

package worker

import (
	"os/exec"
	"strconv"
	"syscall"
)

func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	killer := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = killer.Run()
}
