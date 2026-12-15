package python

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// d is an expected declaration: role, name, description (nil for none) and
// the line and column of each marker.
type d struct {
	role    source.Role
	name    string
	desc    *string
	markers [][2]int
}

// f is an expected finding at a line and column.
type f struct {
	line, col int
	mk        func(source.Position) diag.Diagnostic
}

// row is one source text and everything it is expected to give.
type row struct {
	name  string
	src   string
	decls []d
	finds []f
}

func desc(s string) *string { return &s }

// at returns the position of a line and column of src.
func at(src string, line, col int) source.Position {
	off := 0
	for l := 1; l < line; l++ {
		off += strings.IndexByte(src[off:], '\n') + 1
	}
	return source.Position{Offset: off + col - 1, Line: line, Column: col}
}

// want builds the File a row expects.
func (r row) want() source.File {
	var out source.File
	for _, x := range r.decls {
		dc := source.Declaration{Role: x.role, Name: x.name, Description: x.desc}
		for _, m := range x.markers {
			dc.Markers = append(dc.Markers, at(r.src, m[0], m[1]))
		}
		out.Declarations = append(out.Declarations, dc)
	}
	for _, x := range r.finds {
		out.Findings = append(out.Findings, x.mk(at(r.src, x.line, x.col)))
	}
	diag.Diagnostics(out.Findings).Sort()
	return out
}

// runRows compares the full File of each row.
func runRows(t *testing.T, rows []row) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, want := recognize([]byte(r.src)), r.want()
			if !reflect.DeepEqual(got, want) {
				t.Errorf("source:\n%s\ngot:\n%s\nwant:\n%s", r.src, render(got), render(want))
			}
		})
	}
}

// render writes a File for a failure message.
func render(file source.File) string {
	var b strings.Builder
	for _, x := range file.Declarations {
		dsc := "nil"
		if x.Description != nil {
			dsc = source.Quote(*x.Description)
		}
		fmt.Fprintf(&b, "  decl %s %q desc=%s markers=%v\n", x.Role, x.Name, dsc, x.Markers)
	}
	for _, x := range file.Findings {
		fmt.Fprintf(&b, "  %d:%d %s %q hint=%q\n", x.Line, x.Column, x.Code, x.Message, x.Hint)
	}
	return b.String()
}

// The findings, as functions of their position.

func notBound(root string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.NotBound(p, root) }
}

func renamed(as string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.MarkerRenamed(p, as) }
}

func otherDecorator(class string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.OtherDecorator(p, class) }
}

func conflict(class string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.Conflict(p, class) }
}

func retired(arg string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.Retired(p, arg) }
}

func repeated(arg string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.Repeated(p, arg) }
}

func unknown(arg string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.UnknownArgument(p, arg) }
}

func notLiteral(arg string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.NotLiteral(p, arg) }
}

func badEscape(arg string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.BadEscape(p, arg) }
}

func malformedAt(reason string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.Malformed(p, "Python", reason) }
}

var (
	badForm   = source.BadForm
	unpacked  = source.Unpacked
	nested    = source.Nested
	notOnCls  = source.NotOnClass
	otherCall = source.OtherCall
	bareRef   = source.BareReference
	reserved  = func(p source.Position) diag.Diagnostic { return source.ReservedPin(p, pinName) }
)
