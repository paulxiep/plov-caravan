//go:build control_socket

package main

import "syscall"

func init() {
	during = func() {
		if s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0); err == nil {
			_ = syscall.Close(s)
		}
	}
}
