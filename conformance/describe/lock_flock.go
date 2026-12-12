//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"io"
	"os"
	"syscall"
)

// takeLock takes the description lock: an exclusive flock on the lock file
// at name (not an fcntl record lock, which does not exclude a flock holder on
// Linux). If another process holds it, the waiting line is printed once on
// stderr and the command waits with no time limit. A holder removes the lock
// file when it gives it up, so once the lock is taken, the file locked must
// still be the one at name; if it is not (or name is gone), the command
// starts again. The error, when the lock cannot be taken, is the system's
// reason.
func takeLock(name string, stderr io.Writer) (*os.File, error) {
	wait := waitLine(name, stderr)
	for {
		f, err := openLockFile(name, syscall.O_NONBLOCK)
		if err != nil {
			return nil, reason(err)
		}
		if err := flock(f, wait); err != nil {
			f.Close()
			return nil, reason(err)
		}
		callHook(hookLocked)
		if sameFile(f, name) {
			return f, nil
		}
		f.Close()
	}
}

// flock takes an exclusive flock on f: without waiting first, then, if
// another process holds it, after calling wait, waiting.
func flock(f *os.File, wait func()) error {
	fd := int(f.Fd())
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if err == syscall.EWOULDBLOCK {
			break
		}
		if err != syscall.EINTR {
			return err
		}
	}
	wait()
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX)
		if err != syscall.EINTR {
			return err
		}
	}
}

// sameFile reports whether the open file f is the file now at name (same
// device and inode).
func sameFile(f *os.File, name string) bool {
	var open, now syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &open); err != nil {
		return false
	}
	if err := syscall.Stat(name, &now); err != nil {
		return false
	}
	return open.Dev == now.Dev && open.Ino == now.Ino
}

// releaseLock gives the lock up: it removes the lock file (a failure is
// ignored), then closes it, which releases the flock.
func releaseLock(name string, f *os.File) {
	os.Remove(name)
	f.Close()
}
