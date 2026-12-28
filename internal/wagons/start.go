package wagons

import (
	"fmt"
	"io/fs"

	"github.com/paulxiep/caravan/internal/diag"
	pathtree "github.com/paulxiep/caravan/internal/tree"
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
	r := pathtree.CheckByLstat(fsys, root)
	at := source.Quote(r.At)
	switch r.State {
	case pathtree.Directory:
		return nil
	case pathtree.Missing:
		return rootUnreadable(fmt.Sprintf("there is no directory %s", at), "")
	case pathtree.Link:
		return rootUnreadable(fmt.Sprintf("the directory %s is a symbolic link", at), "name the real directory")
	case pathtree.NotDirectory:
		return rootUnreadable(fmt.Sprintf("%s is not a directory", at), "")
	default:
		// It cannot be examined. The options were checked, so the path is one
		// below the root.
		return rootUnreadable(fmt.Sprintf("the directory %s cannot be read", at), "")
	}
}

func rootUnreadable(message, hint string) *diag.Diagnostic {
	d := diag.New(diag.WagonsRootUnreadable, message)
	d.Hint = hint
	return &d
}
