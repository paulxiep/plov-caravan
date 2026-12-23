package wagons

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/paulxiep/caravan/conformance/wire/description"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

const descriptionSuffix = ".interface.json"

// pathFault is a description path's own fault: the message of its
// wagons.description-name, or "" for none.
func pathFault(p string) string {
	switch {
	case p == "" || strings.HasPrefix(p, "/") || !strings.HasSuffix(p, descriptionSuffix):
		return fmt.Sprintf("the description path %s must be relative and end in %q", source.Quote(p), descriptionSuffix)
	case p[strings.LastIndexByte(p, '/')+1:] == descriptionSuffix:
		return fmt.Sprintf("the description path %s needs a name before %q", source.Quote(p), descriptionSuffix)
	}
	return ""
}

// place is where a description path leads, or why it leads nowhere.
type place uint8

const (
	placed place = iota
	outside
	missing
	unreachable // through a directory that could not be listed, or a name a record cannot hold
)

// resolve follows p from the directory at, one component at a time against
// the inventory, without cleaning and without opening anything. An empty or
// "." component is skipped; ".." is followed, and leaving the root is refused
// even when the path comes back. A link or an exclusion is outside the scan;
// anything but a directory before the last component, and anything but a
// regular file at it, is missing. It returns the plain path from the root.
func resolve(at *directory, p string) (string, place) {
	for rest, more := p, true; more; {
		var name string
		name, rest, more = strings.Cut(rest, "/")
		switch name {
		case "", ".":
			continue
		case "..":
			if at = at.parent; at == nil {
				return "", outside
			}
			continue
		}
		k, ok := at.entries[name]
		switch {
		case at.excluded[name]:
			return "", outside
		case at.entries == nil:
			return "", unreachable
		case !ok:
			return "", missing
		case k == isLink:
			return "", outside
		case k == isUnwritable:
			return "", unreachable
		case !more && k == isFile:
			return join(at.path, name), placed
		case more && k == isDir:
			at = at.children[name]
		default:
			return "", missing
		}
	}
	// The last component was "", "." or "..": a directory, never a file.
	return "", missing
}

// loaded is what reading a description gave; one of its fields is set.
type loaded struct {
	desc       *description.Description
	tooLarge   bool
	unreadable bool
	invalid    *description.Diagnostic
	other      error // a refusal that is not the reader's Diagnostic
}

// descriptions reads each description once, however many markers name it.
type descriptions struct {
	tree  *tree
	found map[string]loaded
}

func (d *descriptions) load(ctx context.Context, p string) (loaded, error) {
	if l, ok := d.found[p]; ok {
		return l, nil
	}
	if err := ctx.Err(); err != nil {
		return loaded{}, err
	}
	var l loaded
	data, err := readLimited(d.tree.fsys, d.tree.at(p))
	switch {
	case errors.Is(err, errTooLarge):
		l.tooLarge = true
	case err != nil:
		l.unreadable = true
	default:
		desc, err := description.Read(data)
		var invalid *description.Diagnostic
		switch {
		case errors.As(err, &invalid):
			l.invalid = invalid
		case err != nil:
			l.other = err
		default:
			l.desc = desc
		}
	}
	d.found[p] = l
	return l, nil
}

// findings for a description, at the declaration's marker unless noted.

func outsideScan(p string) (string, string) {
	return fmt.Sprintf("the description %s is outside the scan", source.Quote(p)),
		"scan a directory that contains it, and do not exclude it"
}

func missingDescription(p string) string {
	return fmt.Sprintf("there is no description at %s", source.Quote(p))
}

func unreadableDescription(p string) string {
	return fmt.Sprintf("the description %s cannot be read", source.Quote(p))
}

func largeDescription(p string) string {
	return fmt.Sprintf("the description %s is larger than %d bytes and was not read", source.Quote(p), MaxFileSize)
}

func staleDescription(p, noun string) string {
	return fmt.Sprintf("the %s was generated from another version or other bytes of the description %s", noun, source.Quote(p))
}

// invalidDescription stands in the description, at the reader's position.
func invalidDescription(path string, l loaded) diag.Diagnostic {
	if l.invalid == nil {
		d := diag.New(diag.WagonsDescriptionInvalid, "the description is not valid: "+source.Printable(l.other.Error()))
		d.File = path
		return d
	}
	d := diag.New(diag.WagonsDescriptionInvalid, "the description is not valid: "+source.Printable(l.invalid.Message))
	d.File, d.Line, d.Column = path, l.invalid.Line, l.invalid.Column
	return d
}
