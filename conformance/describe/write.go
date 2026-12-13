package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// formatAttempts is how many times format --write reads the file before it
// gives up because the file kept changing.
const formatAttempts = 8

// Points at which a test can pause or watch format --write. Each is nil
// outside tests.
var (
	// hookLockWait runs when the description lock is found held by another
	// process, before the command starts to wait for it.
	hookLockWait func()
	// hookLocked runs each time the lock has been taken, before the command
	// checks that the file it locked is still the lock file.
	hookLocked func()
	// hookAfterRead runs after each first read of the file.
	hookAfterRead func()
	// hookTempWritten runs with the temporary file's name as soon as it holds
	// the formatted bytes.
	hookTempWritten func(name string)
	// hookBeforeRename runs after the second read, immediately before the
	// temporary file is renamed over the description.
	hookBeforeRename func()
)

func callHook(h func()) {
	if h != nil {
		h()
	}
}

// formatWrite is format --write. It holds the description lock from before
// its first read of the file until the file has been replaced (or the command
// has decided to write nothing), and replaces the file only if a second read
// finds the bytes it formatted. If the lock cannot be taken it still finds
// out whether there is anything to write, but it never writes.
func formatWrite(path string, stderr io.Writer) int {
	if baseOf(path) == lockFileName {
		fmt.Fprintf(stderr, "describe: cannot write %s: %s is the name of the description lock, not of a description; nothing was written\n", path, lockFileName)
		return 2
	}
	lockName := lockPath(path)
	held, lockErr := takeLock(lockName, stderr)
	if held != nil {
		defer releaseLock(lockName, held)
	}
	for range formatAttempts {
		data, err := readRegular(path)
		if err != nil {
			fmt.Fprintf(stderr, "describe: %v\n", err)
			return 2
		}
		callHook(hookAfterRead)
		out, err := description.Format(data)
		if err != nil {
			return report(stderr, path, err)
		}
		if bytes.Equal(out, data) {
			return 0
		}
		if lockErr != nil {
			fmt.Fprintf(stderr, "describe: cannot write %s: the description lock %s could not be taken (%s); nothing was written\n", path, lockName, lockErr)
			return 2
		}
		// A description this process may not write is not replaced, although
		// a rename in a writable directory would succeed: a read-only file
		// stays as it is.
		if err := checkWritable(path); err != nil {
			fmt.Fprintf(stderr, "describe: %v\n", err)
			return 2
		}
		replaced, err := replaceFile(path, data, out)
		if err != nil {
			fmt.Fprintf(stderr, "describe: %v\n", err)
			return 2
		}
		if replaced {
			return 0
		}
	}
	fmt.Fprintf(stderr, "describe: cannot write %s: the file kept changing while it was read; nothing was written\n", path)
	return 2
}

// readRegular reads the description at path for a command that may write
// it. Anything other than a regular file or a directory (a FIFO, a socket, a
// device) is refused without being opened: a FIFO would block the read
// forever while the command holds the lock. A missing file and a directory
// give the system's own error, as a plain read does.
func readRegular(path string) ([]byte, error) {
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() && !info.IsDir() {
		return nil, fmt.Errorf("cannot read %s: %w", path, errNotRegular)
	}
	return os.ReadFile(path)
}

// checkWritable opens path for writing, without truncating it, and closes it
// at once.
func checkWritable(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

// replaceFile writes out to a temporary file in path's directory, with the
// permission bits of the file at path, and reads path again: if it still
// holds read, the temporary file is renamed over it and replaceFile reports
// true; if not, it reports false. The temporary file never outlives a call
// that did not rename it.
func replaceFile(path string, read, out []byte) (replaced bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	// Created with mode 0600, and given the description's bits before it
	// holds any byte: it never holds the description with broader
	// permissions than the description's.
	tmp, err := os.CreateTemp(dirOf(path), ".caravan-format.*.tmp")
	if err != nil {
		return false, err
	}
	name := tmp.Name()
	defer func() {
		if !replaced {
			os.Remove(name)
		}
	}()
	if err := writeAll(tmp, out, info.Mode().Perm()); err != nil {
		return false, err
	}
	again, err := readRegular(path)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(again, read) {
		return false, nil
	}
	callHook(hookBeforeRename)
	if err := os.Rename(name, path); err != nil {
		return false, err
	}
	// The temporary file was written before the rename: a build that started
	// in between must find the description newer than itself. The file is
	// already replaced, so a failure here is ignored.
	now := time.Now()
	os.Chtimes(path, now, now)
	return true, nil
}

// writeAll gives f the permission bits perm, then writes b to it, syncs it
// and closes it.
func writeAll(f *os.File, b []byte, perm os.FileMode) error {
	err := f.Chmod(perm)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil && hookTempWritten != nil {
		hookTempWritten(f.Name())
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// baseOf returns the file name of path as written: what follows its last
// separator (or its volume name, on Windows).
func baseOf(path string) string {
	dir := dirOf(path)
	if os.IsPathSeparator(dir[len(dir)-1]) {
		return path[len(dir):]
	}
	return path[len(filepath.VolumeName(path)):]
}

// dirOf returns the directory part of path as written, separator included,
// or "." for a bare file name. Unlike filepath.Dir it does not clean the path:
// in "link/../x" the system, not the spelling, decides where ".." leads.
func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if os.IsPathSeparator(path[i]) {
			return path[:i+1]
		}
	}
	// "C:x" on Windows: the current directory of drive C.
	return filepath.VolumeName(path) + "."
}
