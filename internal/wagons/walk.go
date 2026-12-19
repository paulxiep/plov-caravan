package wagons

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// MaxFileSize is the largest source file or description the scan reads, in
// bytes.
const MaxFileSize = 4 << 20

// kind is what a directory entry is, from its type in the listing.
type kind uint8

const (
	isDir kind = iota + 1
	isFile
	isLink
	// isOther is a named pipe, a device, a socket or any irregular file:
	// never opened.
	isOther
	// isUnwritable is an entry whose name a record cannot hold: never opened.
	isUnwritable
)

func kindOf(name string, mode fs.FileMode) kind {
	switch {
	case !writableName(name):
		return isUnwritable
	case mode&fs.ModeSymlink != 0:
		return isLink
	case mode.IsDir():
		return isDir
	case mode.IsRegular():
		return isFile
	default:
		return isOther
	}
}

// directory is one directory the walk reached. Together they are the
// inventory description paths are resolved against, one component at a time,
// with no path rebuilt on the way.
type directory struct {
	path     string // relative to the root, "" for the root
	parent   *directory
	entries  map[string]kind       // nil when it could not be listed
	children map[string]*directory // the directories the walk goes into
	excluded map[string]bool       // the names an exclusion takes out
}

// sourceFile is a source file the walk read and its recognizer's report.
type sourceFile struct {
	path     string     // relative to the root
	dir      *directory // the directory that holds it
	language source.Language
	file     source.File
}

// tree is a scan's view of one root of a file system.
type tree struct {
	fsys fs.FS
	root string // the starting directory, a valid path
	// excluded holds the names the exclusions take out, by the directory that
	// holds them, relative to the root.
	excluded map[string]map[string]bool
}

// at returns the file system's path of rel, a path relative to the root.
func (t *tree) at(rel string) string {
	switch {
	case rel == "":
		return t.root
	case t.root == ".":
		return rel
	default:
		return t.root + "/" + rel
	}
}

// join appends a name to a path relative to the root.
func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// walk lists every directory below the root that is not excluded, reads each
// regular file a language selects, and returns the files, each with its place
// in the inventory, and the findings. It follows no link and opens nothing
// else. Directories wait in a list, so the tree's depth decides no recursion.
// Its error is only the context's.
func (t *tree) walk(ctx context.Context, languages []source.Language) ([]sourceFile, diag.Diagnostics, error) {
	var files []sourceFile
	var found diag.Diagnostics
	pending := []*directory{{excluded: t.excluded[""]}}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		entries, err := fs.ReadDir(t.fsys, t.at(dir.path))
		if err != nil {
			if dir.path == "" {
				found = append(found, *rootUnreadable(fmt.Sprintf("the directory %s cannot be read", source.Quote(t.root)), ""))
			} else {
				found = append(found, pathUnreadable(dir.path, "the directory cannot be read"))
			}
			continue
		}
		dir.entries = make(map[string]kind, len(entries))
		dir.children = map[string]*directory{}
		for _, e := range entries {
			name := e.Name()
			k := kindOf(name, e.Type())
			dir.entries[name] = k
			p := join(dir.path, name)
			switch {
			case k == isUnwritable:
				found = append(found, pathUnreadable(dir.path, fmt.Sprintf("the name %s cannot be written in a record, so it was not read", quoteName(name))))
			case dir.excluded[name]:
				// Excluded: never listed and never read.
			case k == isDir:
				child := &directory{path: p, parent: dir, excluded: t.excluded[p]}
				dir.children[name] = child
				pending = append(pending, child)
			case k == isFile:
				lang, ok := selectLanguage(languages, name)
				if !ok {
					continue
				}
				if err := ctx.Err(); err != nil {
					return nil, nil, err
				}
				data, err := readLimited(t.fsys, t.at(p))
				switch {
				case errors.Is(err, errTooLarge):
					found = append(found, pathUnreadable(p, fmt.Sprintf("the file is larger than %d bytes and was not read", MaxFileSize)))
				case err != nil:
					found = append(found, pathUnreadable(p, "the file cannot be read"))
				default:
					files = append(files, sourceFile{path: p, dir: dir, language: lang, file: lang.Recognize(data)})
				}
			}
		}
	}
	return files, found, nil
}

// selectLanguage returns the language one of whose extensions ends name,
// unless a suffix or prefix the language excepts matches too.
func selectLanguage(languages []source.Language, name string) (source.Language, bool) {
	ends := func(s string) bool { return strings.HasSuffix(name, s) }
	starts := func(s string) bool { return strings.HasPrefix(name, s) }
	for _, l := range languages {
		if slices.ContainsFunc(l.Extensions, ends) &&
			!slices.ContainsFunc(l.Except, ends) &&
			!slices.ContainsFunc(l.ExceptPrefixes, starts) {
			return l, true
		}
	}
	return source.Language{}, false
}

// pathUnreadable is a wagons.path-unreadable at p; the root itself has no
// file.
func pathUnreadable(p, message string) diag.Diagnostic {
	d := diag.New(diag.WagonsPathUnreadable, message)
	d.File = p
	return d
}

// writableName reports whether a record can hold name as a path component:
// valid UTF-8, no backslash, colon, NUL or slash, and not "", "." or "..".
func writableName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "\\:\x00/")
}

// quoteName quotes a name that cannot be written, each byte that makes it so
// written \xNN.
func quoteName(name string) string {
	var b strings.Builder
	for len(name) > 0 {
		r, n := utf8.DecodeRuneInString(name)
		if (r == utf8.RuneError && n == 1) || strings.ContainsRune("\\:\x00/", r) {
			fmt.Fprintf(&b, `\x%02x`, name[0])
		} else {
			b.WriteString(name[:n])
		}
		name = name[n:]
	}
	return `"` + b.String() + `"`
}

var errTooLarge = errors.New("larger than the limit")

// readLimited reads a file, or refuses it with errTooLarge when it holds more
// than MaxFileSize bytes; it reads at most one byte past the limit.
func readLimited(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileSize {
		return nil, errTooLarge
	}
	return data, nil
}
