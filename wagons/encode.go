package wagons

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/paulxiep/caravan/internal/diag"
)

// Encode returns the record's bytes: its JSON value serialized by RFC 8785
// (JSON Canonicalization Scheme), followed by one line feed. A nil list is
// written []. The lists are written in the order given; Encode does not sort
// them. It returns an error, and no bytes, for a string that is not valid
// UTF-8 or a diagnostic the record cannot hold: one with a pointer, a line
// without a file, a column without a line, or a member Diagnostic.AppendJSON
// refuses.
func Encode(l *List) ([]byte, error) {
	if l == nil {
		return nil, errors.New("wagons: no list to encode")
	}
	for i, d := range l.Diagnostics {
		if err := writable(d); err != nil {
			return nil, fmt.Errorf("wagons: diagnostic %d: %w", i, err)
		}
	}
	e := encoder{}
	e.raw(`{"diagnostics":`)
	if e.err == nil {
		e.buf, e.err = l.Diagnostics.AppendJSON(e.buf)
	}
	e.raw(`,"excluded":[`)
	for i, x := range l.Excluded {
		e.comma(i)
		e.str(x)
	}
	e.raw(`],"format":`)
	e.str(Format)
	e.raw(`,"root":`)
	e.str(l.Root)
	e.raw(`,"schemaVersion":`)
	e.str(SchemaVersion)
	e.raw(`,"wagons":[`)
	for i, w := range l.Wagons {
		e.comma(i)
		e.wagon(w)
	}
	e.raw("]}\n")
	if e.err != nil {
		return nil, fmt.Errorf("wagons: %w", e.err)
	}
	return e.buf, nil
}

// writable reports why a diagnostic cannot be written in a record, or nil.
func writable(d diag.Diagnostic) error {
	switch {
	case d.Pointer != "":
		return errors.New("a wagon list has no pointer member")
	case d.Line < 0 || d.Column < 0:
		return errors.New("a line or column below 1")
	case d.Line > 0 && d.File == "":
		return errors.New("a line without a file")
	case d.Column > 0 && d.Line == 0:
		return errors.New("a column without a line")
	}
	return nil
}

// encoder appends to buf until the first error, which it keeps.
type encoder struct {
	buf []byte
	err error
}

func (e *encoder) raw(s string) {
	if e.err == nil {
		e.buf = append(e.buf, s...)
	}
}

func (e *encoder) comma(i int) {
	if i > 0 {
		e.raw(",")
	}
}

func (e *encoder) str(s string) {
	if e.err == nil {
		e.buf, e.err = diag.AppendString(e.buf, s)
	}
}

func (e *encoder) int(n int) {
	if e.err == nil {
		e.buf = strconv.AppendInt(e.buf, int64(n), 10)
	}
}

func (e *encoder) wagon(w Wagon) {
	e.raw(`{"description":`)
	if d := w.Description; d == nil {
		e.raw("null")
	} else {
		e.raw(`{"digest":`)
		e.str(d.Digest)
		e.raw(`,"path":`)
		e.str(d.Path)
		e.raw(`,"version":`)
		e.str(d.Version)
		e.raw("}")
	}
	e.raw(`,"file":`)
	e.str(w.File)
	e.raw(`,"interface":`)
	e.str(w.Interface)
	e.raw(`,"language":`)
	e.str(w.Language)
	e.raw(`,"line":`)
	e.int(w.Line)
	e.raw("}")
}
