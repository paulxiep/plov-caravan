package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// calls are the system calls that end the process once watch has been called: those that open a
// file, that ask for the properties of one by its name, that make a socket or connect one, that
// start a program, and the one that sets up a queue through which the kernel would do any of it.
type calls struct {
	arch    uint32 // as the kernel names it in the data that a filter reads
	seccomp uintptr
	numbers []uint32
}

var callsOf = map[string]calls{
	"amd64": {0xC000003E, 317, []uint32{
		2, 85, 257, 304, 437, // open, creat, openat, open_by_handle_at, openat2
		4, 6, 21, 89, 262, 267, 269, 332, 439, // stat, lstat, access, readlink, newfstatat, readlinkat, faccessat, statx, faccessat2
		41, 42, 53, // socket, connect, socketpair
		59, 322, 425, // execve, execveat, io_uring_setup
	}},
	"arm64": {0xC00000B7, 277, []uint32{
		56, 265, 437, // openat, open_by_handle_at, openat2
		48, 78, 79, 291, 439, // faccessat, readlinkat, newfstatat, statx, faccessat2
		198, 199, 203, // socket, socketpair, connect
		221, 281, 425, // execve, execveat, io_uring_setup
	}},
}

// watch installs a filter of system calls in every thread of the process, and in those that it
// starts later. The kernel then ends the process with the signal SIGSYS at the first of the calls
// above. It needs no privilege, and there is no way back.
func watch() error {
	c, ok := callsOf[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("the numbers of the system calls on %s are not known", runtime.GOARCH)
	}
	const (
		load, equal, answer = 0x20, 0x15, 0x06 // the instructions of the filter that are used
		allow, end          = 0x7fff0000, 0x80000000
		numberAt, archAt    = 0, 4
	)
	code := []syscall.SockFilter{
		{Code: load, K: archAt}, {Code: equal, Jt: 1, K: c.arch}, {Code: answer, K: end},
		{Code: load, K: numberAt},
	}
	for i, number := range c.numbers {
		code = append(code, syscall.SockFilter{Code: equal, Jt: uint8(len(c.numbers) - i), K: number})
	}
	code = append(code, syscall.SockFilter{Code: answer, K: allow}, syscall.SockFilter{Code: answer, K: end})
	program := syscall.SockFprog{Len: uint16(len(code)), Filter: &code[0]}

	// Both calls have to come from one thread: the second is allowed by what the first sets there.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const noNewPrivileges, setFilter, everyThread = 38, 1, 1
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, noNewPrivileges, 1, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("prctl: %w", e)
	}
	thread, _, e := syscall.RawSyscall(c.seccomp, setFilter, everyThread, uintptr(unsafe.Pointer(&program)))
	if e != 0 {
		return fmt.Errorf("seccomp: %w", e)
	}
	if thread != 0 {
		return fmt.Errorf("seccomp: the thread %d cannot take the filter", thread)
	}
	return nil
}
