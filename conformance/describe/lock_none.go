//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package main

import (
	"errors"
	"io"
	"os"
)

// takeLock reports that the lock cannot be taken where the system offers no
// lock the other implementations of the rule share: format --write then
// writes nothing (a file already in its exact form still succeeds).
func takeLock(string, io.Writer) (*os.File, error) {
	return nil, errors.New("this system offers no file lock")
}

func releaseLock(string, *os.File) {}
