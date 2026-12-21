//go:build !windows

package mcp

import "os/exec"

func configureProbeCommand(_ *exec.Cmd) {}
