// Package source is the seam between the wagon scan and the recognizers, one
// per language, that read a source file's markers. A recognizer is a pure
// function over the file's bytes: it opens nothing and knows no path. What it
// reports is what the file's own tokens state; the scan adds the file's path,
// resolves descriptions, checks names and derives the list.
//
// The rules a recognizer follows are published in wire/wagons.md.
package source

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/diag"
)

// MaxNesting is the number of nested brackets a recognizer reads. One more is
// a file that cannot be split into tokens.
const MaxNesting = 256

// MaxNameLength is the number of characters an interface name may have.
const MaxNameLength = 128

// Language is one language the scan lists.
type Language struct {
	// Name is the value of a row's language.
	Name string
	// Extensions select the files, each matched byte for byte at the end of
	// the file's name (".py").
	Extensions []string
	// Except names the endings of files that carry one of Extensions and are
	// not this language's (".d.ts"). The walk refuses them before it opens
	// anything.
	Except []string
	// ExceptPrefixes names prefixes of base filenames that carry one of
	// Extensions and are skipped before opening (for example "_" and ".").
	ExceptPrefixes []string
	// Recognize reads one file's markers. It never panics and always ends,
	// whatever the bytes are.
	Recognize func(data []byte) File
	// ValidName reports whether name may be listed for a declaration that
	// has no description. The scan checks the length itself.
	ValidName func(name string) bool
}

// File is what a recognizer reports about one source file.
type File struct {
	// Declarations are the classes and traits the file's markers declare or,
	// for a generated caller, call, in the order of their first markers.
	Declarations []Declaration
	// Findings are the diagnostics that need nothing but the file's tokens.
	// Line and Column are set and File is not: the scan sets it. A class or
	// trait has either one Declaration or one finding about it, never both.
	Findings []diag.Diagnostic
}

// Role says what a declaration may do.
type Role uint8

const (
	// Declares is a wagon declaration: it gives a row.
	Declares Role = iota
	// Calls is a generated caller, a reference to an interface declared
	// elsewhere: it gives no row, and its description is checked the same.
	Calls
)

// String names the role; an unknown value renders as "Role(n)".
func (r Role) String() string {
	switch r {
	case Declares:
		return "declares"
	case Calls:
		return "calls"
	default:
		return fmt.Sprintf("Role(%d)", uint8(r))
	}
}

// Declaration is one class or trait whose markers were read in full: the
// identity is established, the position is listed, the arguments are literals
// the SDK accepts and the markers agree.
type Declaration struct {
	Role Role
	// Name is the marker's own name: the class or trait identifier, or the
	// string that replaces it, which may be empty.
	Name string
	// Unnamed marks a marker that states no name: its description alone names
	// the wagon, and Name is empty.
	Unnamed bool
	// Description is the path the marker names, as written once its literal
	// is decoded, or nil when it names none.
	Description *string
	// Generated is the version and digest of the description that the
	// module's code was generated from, for a language whose generator
	// states them in the marker; nil for the others. The scan refuses the
	// declaration when the description it reads is not that one.
	Generated *Generated
	// Markers are the positions of the declaration's markers, in order and at
	// least one. Each is one registration the SDK would make; the row stands
	// at the first.
	Markers []Position
}

// Generated is the description a generated module was built from, as its
// marker states it.
type Generated struct {
	Version string
	Digest  string
	// Noun names what was generated, for a finding: "module" when empty.
	Noun string
}

// Position is a place in a file.
type Position struct {
	Offset int // in bytes, from 0
	Line   int // from 1; a line ends at a line feed
	Column int // in bytes, from 1
}

// Lines finds the position of an offset.
type Lines struct {
	starts []int
	size   int
}

// NewLines indexes the lines of data.
func NewLines(data []byte) *Lines {
	l := &Lines{starts: []int{0}, size: len(data)}
	for i, c := range data {
		if c == '\n' {
			l.starts = append(l.starts, i+1)
		}
	}
	return l
}

// At returns the position of offset, held to the file's bounds.
func (l *Lines) At(offset int) Position {
	offset = min(max(offset, 0), l.size)
	n := sort.Search(len(l.starts), func(i int) bool { return l.starts[i] > offset })
	return Position{Offset: offset, Line: n, Column: offset - l.starts[n-1] + 1}
}

// Quote returns s between quotation marks for a message. Every byte that is
// not part of a UTF-8 character is written \xNN, so a message is always valid
// UTF-8; nothing else is changed.
func Quote(s string) string {
	return `"` + Printable(s) + `"`
}

// Printable returns s with every byte that is not part of a UTF-8 character
// written \xNN.
func Printable(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&b, `\x%02x`, s[0])
		} else {
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String()
}
