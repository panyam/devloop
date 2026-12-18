//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// ownGroup runs cmd in its own process group, and makes cancelling it stop
// the whole group, so npm's child, such as tsup --watch, stops too.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
