//go:build !unix

package main

import "os/exec"

// startInOwnGroup has no process groups to use on this platform.
func startInOwnGroup(*exec.Cmd) {}

// killGroup kills the child only.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
