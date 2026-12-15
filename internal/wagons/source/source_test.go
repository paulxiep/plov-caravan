package source

import (
	"testing"
	"unicode/utf8"
)

func TestLines(t *testing.T) {
	l := NewLines([]byte("ab\n\r\n\xc3\xa9x"))
	for _, r := range []struct {
		name                 string
		offset, line, column int
	}{
		{"the start", 0, 1, 1},
		{"a line feed is on the line it ends", 2, 1, 3},
		{"a carriage return is an ordinary byte", 3, 2, 1},
		{"a column counts bytes, not characters", 7, 3, 3},
		{"the end of the file", 8, 3, 4},
		{"past the end is held to the end", 99, 3, 4},
		{"before the start is held to the start", -1, 1, 1},
	} {
		t.Run(r.name, func(t *testing.T) {
			if p := l.At(r.offset); p.Line != r.line || p.Column != r.column {
				t.Errorf("offset %d: got %d:%d, want %d:%d", r.offset, p.Line, p.Column, r.line, r.column)
			}
		})
	}
	if p := NewLines(nil).At(0); p != (Position{Offset: 0, Line: 1, Column: 1}) {
		t.Errorf("an empty file: %+v", p)
	}
}

func TestQuote(t *testing.T) {
	for _, r := range []struct{ name, in, want string }{
		{"plain text", "Orders", `"Orders"`},
		{"a character outside ASCII is itself", "Café", `"Café"`},
		{"a byte that is no character", "a\xffb", `"a\xffb"`},
		{"a cut character beside a whole one", "\xc3é", `"\xc3é"`},
		{"the replacement character is itself", "�", "\"�\""},
	} {
		t.Run(r.name, func(t *testing.T) {
			got := Quote(r.in)
			if got != r.want || !utf8.ValidString(got) {
				t.Errorf("got %q, want %q", got, r.want)
			}
		})
	}
}

func TestRoleString(t *testing.T) {
	if Declares.String() != "declares" || Calls.String() != "calls" || Role(9).String() != "Role(9)" {
		t.Errorf("got %s, %s, %s", Declares, Calls, Role(9))
	}
}
