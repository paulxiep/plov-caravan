package wagons

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// checkStart checks each component of the starting directory, in order,
// before it is entered: by Lstat when the file system has it, so that no
// parent directory is listed, else by the component's entry in its parent's
// listing. A link, a missing component, one that is not a directory, or one
// that cannot be examined gives the record's one wagons.root-unreadable,
// naming the path up to that component. Listing the starting directory itself
// is the walk's first step.
func checkStart(fsys fs.FS, root string) *diag.Diagnostic {
	if root == "." {
		return nil
	}
	parts := strings.Split(root, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		parent := "."
		if i > 0 {
			parent = strings.Join(parts[:i], "/")
		}
		mode, found, unreadable := entryMode(fsys, parent, at, parts[i])
		switch {
		case unreadable != "":
			return rootUnreadable(fmt.Sprintf("the directory %s cannot be read", source.Quote(unreadable)), "")
		case !found:
			return rootUnreadable(fmt.Sprintf("there is no directory %s", source.Quote(at)), "")
		case mode&fs.ModeSymlink != 0:
			return rootUnreadable(fmt.Sprintf("the directory %s is a symbolic link", source.Quote(at)), "name the real directory")
		case !mode.IsDir():
			return rootUnreadable(fmt.Sprintf("%s is not a directory", source.Quote(at)), "")
		}
	}
	return nil
}

// entryMode returns the type of the entry at, named name in parent, and
// whether it exists; or, in unreadable, the directory that could not be
// examined.
func entryMode(fsys fs.FS, parent, at, name string) (mode fs.FileMode, found bool, unreadable string) {
	if rl, ok := fsys.(fs.ReadLinkFS); ok {
		info, err := rl.Lstat(at)
		switch {
		case err == nil:
			return info.Mode().Type(), true, ""
		case errors.Is(err, fs.ErrNotExist):
			return 0, false, ""
		default:
			return 0, false, at
		}
	}
	entries, err := fs.ReadDir(fsys, parent)
	if err != nil {
		return 0, false, parent
	}
	for _, e := range entries {
		if e.Name() == name {
			return e.Type(), true, ""
		}
	}
	return 0, false, ""
}

func rootUnreadable(message, hint string) *diag.Diagnostic {
	d := diag.New(diag.WagonsRootUnreadable, message)
	d.Hint = hint
	return &d
}
