package wagons

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
	"github.com/paulxiep/caravan/wagons"
)

// ErrInvalidOptions is wrapped by the error Scan returns when it refuses its
// options; the diagnostics then hold one wagons.options-invalid.
var ErrInvalidOptions = errors.New("wagons: invalid options")

const pathHint = `write a slash-separated path relative to the file system's root, ` +
	`with no empty, "." or ".." component and no backslash, colon or NUL; "." is the root itself`

// validPath reports whether p names a place in an fs.FS that a record can
// write: fs.ValidPath, valid UTF-8, and no backslash, colon or NUL.
func validPath(p string) bool {
	return fs.ValidPath(p) && utf8.ValidString(p) && !strings.ContainsAny(p, "\\:\x00")
}

// checkOptions returns the directory to scan ("." for none) or the one
// diagnostic that refuses the options: the first invalid one, Dir before the
// exclusions.
func checkOptions(fsys fs.FS, opts wagons.Options) (string, *diag.Diagnostic) {
	refuse := func(message string) (string, *diag.Diagnostic) {
		d := diag.New(diag.WagonsOptionsInvalid, message)
		d.Hint = pathHint
		return "", &d
	}
	if fsys == nil {
		d := diag.New(diag.WagonsOptionsInvalid, "there is no file system to scan")
		return "", &d
	}
	root := opts.Dir
	if root == "" {
		root = "."
	}
	if !validPath(root) {
		return refuse(fmt.Sprintf("Dir %s is not a path below the file system's root", source.Quote(opts.Dir)))
	}
	for _, e := range opts.Exclude {
		if !validPath(e) {
			return refuse(fmt.Sprintf("the Exclude entry %s is not a path below the file system's root", source.Quote(e)))
		}
	}
	return root, nil
}

// within returns p relative to root, and whether p is root or below it.
// Both are valid paths; root "." contains everything.
func within(root, p string) (string, bool) {
	switch {
	case root == ".":
		return p, true
	case p == root:
		return ".", true
	default:
		rel, ok := strings.CutPrefix(p, root+"/")
		return rel, ok
	}
}

// exclusions returns the record's excluded list: each exclusion that applies
// within root, relative to it, without duplicates, sorted by bytes. One that
// is root or above it is ".". The paths are valid, so already clean.
func exclusions(root string, exclude []string) []string {
	out := []string{}
	for _, e := range exclude {
		rel, ok := within(root, e)
		if !ok {
			if _, above := within(e, root); !above {
				continue
			}
			rel = "."
		}
		if !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	slices.Sort(out)
	return out
}
