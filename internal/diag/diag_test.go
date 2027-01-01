package diag

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSeverityString(t *testing.T) {
	for _, tc := range []struct {
		s    Severity
		want string
	}{
		{SeverityError, "error"},
		{SeverityWarning, "warning"},
		{0, "Severity(0)"},
		{7, "Severity(7)"},
		{-1, "Severity(-1)"},
	} {
		if got := tc.s.String(); got != tc.want {
			t.Errorf("Severity(%d).String() = %q, want %q", int(tc.s), got, tc.want)
		}
	}
	if SeverityError != 1 || SeverityWarning != 2 {
		t.Errorf("severity values changed: %d, %d", SeverityError, SeverityWarning)
	}
}

// TestSeverityFormats checks the exact text, since package fmt turns a panic in
// String into text of its own.
func TestSeverityFormats(t *testing.T) {
	for _, tc := range []struct {
		s             Severity
		text, decimal string
	}{
		{SeverityWarning, "warning", "2"},
		{0, "Severity(0)", "0"},
		{7, "Severity(7)", "7"},
		{-1, "Severity(-1)", "-1"},
		{math.MaxInt, fmt.Sprintf("Severity(%d)", math.MaxInt), strconv.Itoa(math.MaxInt)},
		{math.MinInt, fmt.Sprintf("Severity(%d)", math.MinInt), strconv.Itoa(math.MinInt)},
	} {
		got := []string{tc.s.String(), fmt.Sprintf("%v", tc.s), fmt.Sprintf("%s", tc.s), fmt.Sprintf("%q", tc.s), fmt.Sprintf("%d", tc.s)}
		want := []string{tc.text, tc.text, tc.text, strconv.Quote(tc.text), tc.decimal}
		if !slices.Equal(got, want) {
			t.Errorf("Severity(%s): String, %%v, %%s, %%q, %%d = %q, want %q", tc.decimal, got, want)
		}
		if got, err := json.Marshal(tc.s); err != nil || string(got) != tc.decimal {
			t.Errorf("Severity(%s): json.Marshal = %s, %v; want the number", tc.decimal, got, err)
		}
	}
}

func TestHasErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Diagnostics
		want bool
	}{
		{"nil", nil, false},
		{"empty", Diagnostics{}, false},
		{"warning only", Diagnostics{{Severity: SeverityWarning}}, false},
		{"unknown only", Diagnostics{{Severity: 9}}, false},
		{"one error", Diagnostics{{Severity: SeverityWarning}, {Severity: SeverityError}}, true},
	} {
		if got := tc.d.HasErrors(); got != tc.want {
			t.Errorf("%s: HasErrors() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSort(t *testing.T) {
	mk := func(file string, line, col int, code, msg, hint string) Diagnostic {
		return Diagnostic{Severity: SeverityError, File: file, Line: line, Column: col, Code: code, Message: msg, Hint: hint}
	}
	in := Diagnostics{
		mk("b.py", 1, 1, "a.x", "m", ""),
		mk("a.py", 2, 1, "a.x", "m", ""),
		mk("a.py", 1, 2, "a.x", "m", ""),
		mk("a.py", 1, 1, "b.x", "m", ""),
		mk("a.py", 1, 1, "a.x", "n", ""),
		mk("a.py", 1, 1, "a.x", "m", "second"), // equal to the next in all keys: stays first
		mk("a.py", 1, 1, "a.x", "m", "third"),
		mk("", 9, 9, "z.x", "z", ""),
		mk("B.py", 1, 1, "a.x", "m", ""),
	}
	in.Sort()
	keys := make([]string, len(in))
	for i, d := range in {
		keys[i] = strings.Join([]string{d.File, itoa(d.Line), itoa(d.Column), d.Code, d.Message, d.Hint}, "|")
	}
	wantKeys := []string{
		"|9|9|z.x|z|",
		"B.py|1|1|a.x|m|",
		"a.py|1|1|a.x|m|second",
		"a.py|1|1|a.x|m|third",
		"a.py|1|1|a.x|n|",
		"a.py|1|1|b.x|m|",
		"a.py|1|2|a.x|m|",
		"a.py|2|1|a.x|m|",
		"b.py|1|1|a.x|m|",
	}
	if strings.Join(keys, "\n") != strings.Join(wantKeys, "\n") {
		t.Errorf("sorted order:\n%s\nwant:\n%s", strings.Join(keys, "\n"), strings.Join(wantKeys, "\n"))
	}
}

func itoa(n int) string { return string(appendInt(nil, n)) }

func appendInt(b []byte, n int) []byte {
	if n >= 10 {
		b = appendInt(b, n/10)
	}
	return append(b, byte('0'+n%10))
}

func TestNew(t *testing.T) {
	d := New(WagonsMarkerNotListed, "m")
	if d != (Diagnostic{Severity: SeverityWarning, Code: "wagons.marker-not-listed", Message: "m"}) {
		t.Errorf("New = %+v", d)
	}
	z := New(Code{}, "m")
	if z.Code != "" || z.Severity != SeverityError {
		t.Errorf("New(zero) = %+v", z)
	}
}

// TestNewReserved takes a retired code from the catalog by a name the source checks
// cannot see.
func TestNewReserved(t *testing.T) {
	old := catalog
	t.Cleanup(func() { catalog = old })
	catalog = append(slices.Clone(old), reserved(entry("definition", "retired", SeverityWarning, "m")))
	name := strings.Join([]string{"definition", "retired"}, ".")
	c, ok := Lookup(name)
	if !ok || !c.Reserved() || c.String() != name || !slices.Contains(Codes(), c) {
		t.Fatalf("Lookup(%q) = %v, %v; want the reserved entry, which Codes lists too", name, c, ok)
	}
	if d, want := New(c, "text"), New(Code{}, "text"); d != want || d != (Diagnostic{Severity: SeverityError, Message: "text"}) {
		t.Errorf("New(reserved) = %+v, want what the zero Code gives, %+v", d, want)
	}
}

func TestText(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Diagnostic
		want string
	}{
		{"full", Diagnostic{SeverityError, "wagons.name-invalid", "/p", "a/b.py", 3, 5, "bad name", "fix it"},
			"a/b.py:3:5: error: bad name [wagons.name-invalid]\n  hint: fix it"},
		{"no hint", Diagnostic{Severity: SeverityWarning, Code: "c.d", File: "f", Line: 2, Column: 1, Message: "m"},
			"f:2:1: warning: m [c.d]"},
		{"line only", Diagnostic{Severity: SeverityError, Code: "c.d", File: "f", Line: 2, Message: "m"},
			"f:2: error: m [c.d]"},
		{"file only", Diagnostic{Severity: SeverityError, Code: "c.d", File: "f", Message: "m"},
			"f: error: m [c.d]"},
		{"no file", Diagnostic{Severity: SeverityError, Code: "c.d", Message: "m", Hint: "h"},
			"error: m [c.d]\n  hint: h"},
		{"no code", Diagnostic{Severity: SeverityError, Message: "m"}, "error: m"},
		{"column without line", Diagnostic{Severity: SeverityError, File: "f", Column: 4, Message: "m"}, "f: error: m"},
		{"unknown severity", Diagnostic{Severity: 5, Message: "m"}, "Severity(5): m"},
	} {
		if got := tc.d.Text(); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
	list := Diagnostics{{Severity: SeverityError, Message: "a"}, {Severity: SeverityWarning, Message: "b", Hint: "h"}}
	if got, want := list.Text(), "error: a\nwarning: b\n  hint: h\n"; got != want {
		t.Errorf("list text %q, want %q", got, want)
	}
	if Diagnostics(nil).Text() != "" {
		t.Error("nil list text is not empty")
	}
}

func TestAppendString(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"empty", "", `""`},
		{"plain", "abc", `"abc"`},
		{"quote and backslash", "a\"b\\c", `"a\"b\\c"`},
		{"short escapes", "\b\t\n\f\r", `"\b\t\n\f\r"`},
		{"other controls", "\x00\x01\x0b\x0e\x1f", `"\u0000\u0001\u000b\u000e\u001f"`},
		{"literal specials", "<>&/\x7f", "\"<>&/\x7f\""},
		{"line separators", "\u2028\u2029", "\"\u2028\u2029\""},
		{"non-ASCII", "é日本😀", "\"é日本😀\""},
	} {
		got, err := AppendString([]byte("x"), tc.in)
		if err != nil || string(got) != "x"+tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, "x"+tc.want)
		}
	}
}

func TestAppendStringInvalidUTF8(t *testing.T) {
	for _, in := range []string{"\xff", "a\xc3", "\xed\xa0\x80", "\xc0\xaf"} {
		got, err := AppendString([]byte("keep"), in)
		if !errors.Is(err, ErrInvalidUTF8) || string(got) != "keep" {
			t.Errorf("%q: got %q, %v; want dst unchanged and ErrInvalidUTF8", in, got, err)
		}
	}
}

func TestDiagnosticJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Diagnostic
		want string
	}{
		{"full", Diagnostic{SeverityError, "wagons.name-invalid", "/p/0", "a/b.py", 3, 5, "bad <name> & \"x\"", "fix\tit"},
			`{"code":"wagons.name-invalid","column":5,"file":"a/b.py","hint":"fix\tit","line":3,"message":"bad <name> & \"x\"","pointer":"/p/0","severity":"error"}`},
		{"minimal", Diagnostic{Severity: SeverityWarning, Code: "wagons.marker-not-listed", Message: "m"},
			`{"code":"wagons.marker-not-listed","message":"m","severity":"warning"}`},
		{"column without line", Diagnostic{Severity: SeverityError, Code: "c.d", File: "f", Column: 4, Message: "m"},
			`{"code":"c.d","file":"f","message":"m","severity":"error"}`},
		{"line without file", Diagnostic{Severity: SeverityError, Code: "c.d", Line: 2, Column: 4, Message: "m"},
			`{"code":"c.d","message":"m","severity":"error"}`},
		{"file and line", Diagnostic{Severity: SeverityError, Code: "c.d", File: "é.py", Line: 7, Message: "日本"},
			"{\"code\":\"c.d\",\"file\":\"é.py\",\"line\":7,\"message\":\"日本\",\"severity\":\"error\"}"},
	} {
		got, err := tc.d.AppendJSON(nil)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s:\n got %s, %v\nwant %s", tc.name, got, err, tc.want)
		}
	}
}

func TestDiagnosticJSONErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Diagnostic
	}{
		{"unknown severity", Diagnostic{Severity: 3, Code: "c.d", Message: "m"}},
		{"zero severity", Diagnostic{Code: "c.d", Message: "m"}},
		{"bad message", Diagnostic{Severity: SeverityError, Code: "c.d", Message: "\xff"}},
		{"bad file", Diagnostic{Severity: SeverityError, Code: "c.d", File: "\xff", Message: "m"}},
		{"no code", Diagnostic{Severity: SeverityError, Message: "m"}},
		{"no message", Diagnostic{Severity: SeverityError, Code: "c.d"}},
	} {
		got, err := tc.d.AppendJSON([]byte("keep"))
		if err == nil || string(got) != "keep" {
			t.Errorf("%s: got %q, %v; want an error and dst unchanged", tc.name, got, err)
		}
	}
	got, err := Diagnostics{{Severity: SeverityError, Code: "c.d", Message: "ok"}, {Severity: SeverityError, Code: "c.d", Message: "\xff"}}.AppendJSON([]byte("keep"))
	if err == nil || !errors.Is(err, ErrInvalidUTF8) || string(got) != "keep" {
		t.Errorf("list: got %q, %v", got, err)
	}
}

func TestDiagnosticsJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Diagnostics
		want string
	}{
		{"nil", nil, `[]`},
		{"empty", Diagnostics{}, `[]`},
		{"two", Diagnostics{
			{Severity: SeverityError, Code: "a.b", Message: "x"},
			{Severity: SeverityWarning, Code: "a.c", File: "f", Line: 1, Column: 1, Message: "y"},
		}, `[{"code":"a.b","message":"x","severity":"error"},{"code":"a.c","column":1,"file":"f","line":1,"message":"y","severity":"warning"}]`},
	} {
		got, err := tc.d.AppendJSON(nil)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: got %s, %v; want %s", tc.name, got, err, tc.want)
		}
	}
}
