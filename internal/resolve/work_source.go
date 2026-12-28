package resolve

import (
	"io/fs"
	"strings"
)

// listings are the directories of the project's tree that one call has listed. Each is
// listed once, however many entries lie below it, and every name that comes back is
// paid for when it does. A name is looked at once and then only looked up, so it costs
// by its own length. To look one up is a look like any other.
//
// Once the work has run out, nothing more is asked.
type listings struct {
	tree   fs.FS
	work   *work
	listed map[string]listing
}

type listing struct {
	members map[string]fs.DirEntry
	err     error
}

// listingsOf returns nil where there is no tree.
func listingsOf(tree fs.FS, w *work) *listings {
	if tree == nil {
		return nil
	}
	return &listings{tree: tree, work: w, listed: map[string]listing{}}
}

func (l *listings) of(directory string) listing {
	if known, ok := l.listed[directory]; ok {
		return known
	}
	entries, err := fs.ReadDir(l.tree, directory)
	steps := 0
	for _, e := range entries {
		steps += stepsOf(len(e.Name()))
	}
	if !l.work.pay(steps) {
		return listing{err: fs.ErrInvalid}
	}
	found := listing{err: err, members: make(map[string]fs.DirEntry, len(entries))}
	for _, e := range entries {
		if _, there := found.members[e.Name()]; !there {
			found.members[e.Name()] = e
		}
	}
	l.listed[directory] = found
	return found
}

// wayTo is the tree as a walk to one path sees it. A directory above the path shows the
// one member that the walk goes on to, and the path itself its manifests. So a walk does
// not go through the whole of a directory that is large.
type wayTo struct {
	*listings
	path string
}

// wayTo returns nil where there is no tree.
func (l *listings) wayTo(path string) fs.FS {
	if l == nil {
		return nil
	}
	return wayTo{l, path}
}

// Open is there for fs.FS. A walk lists directories and opens nothing.
func (w wayTo) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
}

func (w wayTo) ReadDir(directory string) ([]fs.DirEntry, error) {
	if !w.work.take(1) {
		return nil, fs.ErrInvalid
	}
	found := w.of(directory)
	if found.err != nil {
		return nil, found.err
	}
	names := namesOfManifests
	if directory != w.path {
		below := w.path
		if directory != "." {
			below = strings.TrimPrefix(w.path, directory+"/")
		}
		next, _, _ := strings.Cut(below, "/")
		names = []string{next}
	}
	var out []fs.DirEntry
	for _, name := range names {
		if e, ok := found.members[name]; ok {
			out = append(out, e)
		}
	}
	return out, nil
}
