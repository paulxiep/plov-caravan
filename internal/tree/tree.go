// Package tree examines a path of a file system one component at a time and
// follows no link. It says what it found and words nothing: each caller has
// its own finding to write.
package tree

import (
	"errors"
	"io/fs"
	"strings"
)

// State is what a walk to a directory came to.
type State uint8

const (
	// Directory says that nothing is wrong: every component is a directory.
	Directory State = iota
	// Missing says that a component does not exist.
	Missing
	// Link says that a component is a symbolic link, which is not followed.
	Link
	// NotDirectory says that a component is neither a directory nor a link.
	NotDirectory
	// Unreadable says that a component cannot be examined, or that a directory
	// cannot be listed.
	Unreadable
	// Outside says that the path is not one below the root, or is not in its
	// shortest form. Nothing was asked of the file system.
	Outside
)

// Result is what a walk came to, and where.
type Result struct {
	State State
	// At is the path up to and including the component the state is about. It
	// is the whole path when the state is Directory or Outside.
	At string
}

// Check walks to the directory that path names, from the left, and stops at the
// first component that is not a directory. The path is relative to the root of
// fsys, slash-separated and in its shortest form; "." is the root, for which
// nothing is asked.
//
// What a component is comes from its entry in its parent's listing, and from
// nothing else. A listing never resolves a link, whatever wraps the file
// system. An Lstat can: the one of a file system made by fs.Sub calls Stat when
// the file system below it has no Lstat, and Stat follows the link. A listing
// also holds each name as it is written, so a name in another letter case is
// missing, on every disk.
//
// The cost is one listing of each parent, from the root on, and a parent that
// cannot be listed is Unreadable even where its members could be opened. The
// directory itself is not listed; List does that as well.
func Check(fsys fs.FS, path string) Result {
	return walk(path, func(parent, at, name string) Result { return listed(fsys, parent, at, name) })
}

// List is Check, and then the entries of the directory, listed once. There are
// no entries unless the state is Directory.
func List(fsys fs.FS, path string) ([]fs.DirEntry, Result) {
	r := Check(fsys, path)
	if r.State != Directory {
		return nil, r
	}
	entries, err := fs.ReadDir(fsys, path)
	if err != nil {
		return nil, Result{Unreadable, path}
	}
	return entries, r
}

// CheckByLstat is Check with the word of the file system's own Lstat, where it
// has that method, so that no parent of the directory is listed. It is for a
// caller that promises to list nothing outside the directory it was given, as
// the wagon scan does. It follows no link only as far as that Lstat follows
// none, and it finds a name in another letter case where the disk does. Without
// an Lstat it is Check.
func CheckByLstat(fsys fs.FS, path string) Result {
	links, ok := fsys.(fs.ReadLinkFS)
	if !ok {
		return Check(fsys, path)
	}
	return walk(path, func(_, at, _ string) Result {
		info, err := links.Lstat(at)
		switch {
		case err == nil:
			return Result{stateOf(info.Mode()), at}
		case errors.Is(err, fs.ErrNotExist):
			return Result{Missing, at}
		default:
			return Result{Unreadable, at}
		}
	})
}

// walk examines each component of path in turn, given its parent, the path up
// to it and its name, and stops at the first that is not a directory.
func walk(path string, examine func(parent, at, name string) Result) Result {
	if !fs.ValidPath(path) {
		return Result{Outside, path}
	}
	if path == "." {
		return Result{Directory, path}
	}
	parent := "."
	parts := strings.Split(path, "/")
	for i, name := range parts {
		at := strings.Join(parts[:i+1], "/")
		if r := examine(parent, at, name); r.State != Directory {
			return r
		}
		parent = at
	}
	return Result{Directory, path}
}

// listed examines a component by its entry in its parent's listing.
func listed(fsys fs.FS, parent, at, name string) Result {
	entries, err := fs.ReadDir(fsys, parent)
	if err != nil {
		return Result{Unreadable, parent}
	}
	for _, e := range entries {
		if e.Name() == name {
			return Result{stateOf(e.Type()), at}
		}
	}
	return Result{Missing, at}
}

func stateOf(mode fs.FileMode) State {
	switch {
	case mode&fs.ModeSymlink != 0:
		return Link
	case mode.IsDir():
		return Directory
	default:
		return NotDirectory
	}
}
