//go:build unix

package main

import (
	"syscall"
	"testing"
	"time"
)

// A runner that holds the 8080 reservation and is paused (stopped, so its
// token neither greets nor closes) is waited for, not taken for another
// program: once it resumes and lets go, the waiting case reserves 8080.
func TestDefaultPortWaitsForAPausedRunner(t *testing.T) {
	other := startHeldHelper(t, portHelperCmd("hold-default"))
	if other.line != "held" {
		t.Fatalf("the other runner could not hold port 8080: %q", other.line)
	}
	owner := other.cmd.Process
	if err := owner.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Signal(syscall.SIGCONT) })
	const paused = 2400 * time.Millisecond
	resumed := make(chan error, 1)
	time.AfterFunc(paused, func() {
		err := owner.Signal(syscall.SIGCONT)
		other.stop()
		resumed <- err
	})
	start := time.Now()
	release, err := reserveDefaultPort(start.Add(10 * time.Second))
	took := time.Since(start)
	if err == nil {
		release()
	}
	if rerr := <-resumed; rerr != nil {
		t.Fatal(rerr)
	}
	if err != nil || took < paused {
		t.Fatalf("with a paused runner holding 8080 for %s, the reservation returned after %s with %v", paused, took, err)
	}
}
