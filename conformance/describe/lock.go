package main

// The description lock: every Caravan command that writes a description file
// (the Rust SDK's export, the Python SDK's export, format --write and
// generate, and this command's format --write) holds an exclusive lock on
// one file beside the description, so that a command that keeps the file's
// version cannot put back a version another command has just published.
// Because the lock file is in the description's own directory, whoever can
// replace the description can take the lock, by any spelling of the path and
// from any environment. README.md states the rule.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// lockFileName is the lock file's name, in the description's directory.
const lockFileName = ".caravan-description.lock"

// errNotRegular is the reason given when something other than a regular file
// has the lock file's name.
var errNotRegular = errors.New("not a regular file")

// errNotEmpty is the reason given when the file at the lock file's name has
// bytes in it: a lock file is an empty regular file.
var errNotEmpty = errors.New("not an empty file")

// lockPath returns the lock file for the description at path: the directory
// part of path exactly as given ("." when there is none) joined with
// lockFileName. It is not cleaned or resolved: the system resolves links and
// ".." when it opens it, so every spelling of one directory reaches one file.
func lockPath(path string) string {
	dir := dirOf(path)
	if os.IsPathSeparator(dir[len(dir)-1]) {
		return dir + lockFileName
	}
	return dir + string(filepath.Separator) + lockFileName
}

// openLockFile opens the lock file at name: read-write, created with mode
// 0666 less the umask, or read-only if read-write is refused for lack of
// permission. What is not a regular file is never opened, and a file with
// bytes in it is not a lock file. extra is added to
// the open flags (on Unix O_NONBLOCK, so that a FIFO put there between the
// look and the open cannot block the open).
func openLockFile(name string, extra int) (*os.File, error) {
	if info, err := os.Stat(name); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errNotRegular
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|extra, 0o666)
	if errors.Is(err, fs.ErrPermission) {
		// The reason given stays the first one: in a directory the process
		// cannot write, the read-only open finds nothing to open.
		if ro, rerr := os.OpenFile(name, os.O_RDONLY|extra, 0); rerr == nil {
			f, err = ro, nil
		}
	}
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	switch {
	case err != nil:
		f.Close()
		return nil, err
	case !info.Mode().IsRegular():
		f.Close()
		return nil, errNotRegular
	case info.Size() != 0:
		// No command writes to a lock file: one with bytes in it is another
		// file (a description reached through a link to this name, or this
		// name in other letter case on a file system that ignores case). It
		// is not taken for the lock, and so never removed.
		f.Close()
		return nil, errNotEmpty
	}
	return f, nil
}

// waitLine returns the function that says once on stderr that the lock file
// name is held by another process, and lets a test know.
func waitLine(name string, stderr io.Writer) func() {
	said := false
	return func() {
		if !said {
			said = true
			fmt.Fprintf(stderr, "describe: waiting for the lock file %s: another process holds it\n", name)
		}
		callHook(hookLockWait)
	}
}

// reason returns the system's reason for err, without the operation and
// path an *fs.PathError adds.
func reason(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var se *os.SyscallError
	if errors.As(err, &se) {
		return se.Err
	}
	return err
}
