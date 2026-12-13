//go:build !unix

package main

import (
	"os/exec"
	"syscall"
)

// startInOwnGroup has no process groups to use on this platform.
func startInOwnGroup(*exec.Cmd) {}

// killGroup kills the child only.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// exclusiveBind leaves the socket as it is: Go asks for no address reuse on
// these systems.
func exclusiveBind(string, string, syscall.RawConn) error { return nil }
