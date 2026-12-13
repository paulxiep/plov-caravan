//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// startInOwnGroup makes the child the leader of a new process group.
func startInOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup kills the child's whole process group; it is a no-op before start.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

// exclusiveBind clears SO_REUSEADDR, which Go sets on every listener, so that
// a bind made to check a port fails wherever a child that does not set it
// would fail: also on a port whose earlier connections are in TIME_WAIT.
func exclusiveBind(_, _ string, c syscall.RawConn) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
	}); err != nil {
		return err
	}
	return serr
}
