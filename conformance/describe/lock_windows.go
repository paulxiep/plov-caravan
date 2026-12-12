//go:build windows

package main

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

var procLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const (
	lockfileFailImmediately               = 0x1
	lockfileExclusiveLock                 = 0x2
	errorLockViolation      syscall.Errno = 33
)

// takeLock takes the description lock: an exclusive LockFileEx lock on the
// first byte of the lock file at name. The other implementations lock a range
// that also starts at byte 0 (the first byte, or the whole file), and
// overlapping ranges exclude each other. If another process holds it, the
// waiting line is printed once on stderr and the command waits with no time
// limit. The lock file is never removed on Windows, so the file locked is
// always the lock file and there is nothing to check again. The error, when
// the lock cannot be taken, is the system's reason.
func takeLock(name string, stderr io.Writer) (*os.File, error) {
	if err := procLockFileEx.Find(); err != nil {
		return nil, err
	}
	f, err := openLockFile(name, 0)
	if err != nil {
		return nil, reason(err)
	}
	h := syscall.Handle(f.Fd())
	err = lockFileEx(h, lockfileExclusiveLock|lockfileFailImmediately)
	if err == errorLockViolation {
		waitLine(name, stderr)()
		err = lockFileEx(h, lockfileExclusiveLock)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	callHook(hookLocked)
	return f, nil
}

// lockFileEx locks one byte at offset 0 of the file open as h.
func lockFileEx(h syscall.Handle, flags uint32) error {
	var ol syscall.Overlapped // Offset and OffsetHigh 0: the range starts at byte 0.
	r, _, err := procLockFileEx.Call(uintptr(h), uintptr(flags), 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r != 0 {
		return nil
	}
	if errno, ok := err.(syscall.Errno); ok && errno != 0 {
		return errno
	}
	return syscall.EINVAL
}

// releaseLock gives the lock up by closing the lock file. On Windows the
// lock file is not removed: removing a file another process has open behaves
// differently from one language to another there, so it stays in the
// directory.
func releaseLock(_ string, f *os.File) {
	f.Close()
}
