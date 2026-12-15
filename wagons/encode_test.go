package wagons

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// record returns the bytes Encode gives for a list with one diagnostic whose
// message is msg, and its error.
func record(msg string) ([]byte, error) {
	return Encode(&List{Root: ".", Diagnostics: diag.Diagnostics{
		{Severity: diag.SeverityWarning, Code: "wagons.marker-not-listed", Message: msg},
	}})
}

func TestEncodePublishedExample(t *testing.T) {
	// The record of wire/wagons.md §5, byte for byte.
	want := `{"diagnostics":[{"code":"wagons.marker-not-listed","column":5,"file":"orders.py","hint":"declare it at module level","line":14,"message":"a wagon declared inside a class or function is not listed","severity":"warning"}],"excluded":[],"format":"build.caravanserai.wagons","root":"examples/shop","schemaVersion":"0.1.0","wagons":[{"description":{"digest":"sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc","path":"sample.interface.json","version":"1.0.0"},"file":"orders.py","interface":"Sample","language":"python","line":4}]}` + "\n"
	got, err := Encode(&List{
		Root: "examples/shop",
		Wagons: []Wagon{{Interface: "Sample", Language: "python", File: "orders.py", Line: 4, Description: &Description{
			Path: "sample.interface.json", Version: "1.0.0",
			Digest: "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc",
		}}},
		Diagnostics: diag.Diagnostics{{
			Severity: diag.SeverityWarning, Code: "wagons.marker-not-listed", File: "orders.py", Line: 14, Column: 5,
			Message: "a wagon declared inside a class or function is not listed", Hint: "declare it at module level",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestEncodeEmptyLists(t *testing.T) {
	want := `{"diagnostics":[],"excluded":[],"format":"build.caravanserai.wagons","root":".","schemaVersion":"0.1.0","wagons":[]}` + "\n"
	for _, tc := range []struct {
		name string
		l    *List
	}{
		{"nil lists", &List{Root: "."}},
		{"empty lists", &List{Root: ".", Excluded: []string{}, Wagons: []Wagon{}, Diagnostics: diag.Diagnostics{}}},
	} {
		got, err := Encode(tc.l)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, want)
		}
	}
}

func TestEncodeKeepsOrder(t *testing.T) {
	got, err := Encode(&List{Root: ".", Excluded: []string{"z", "a"}, Wagons: []Wagon{
		{Interface: "B", Language: "rust", File: "z.rs", Line: 1},
		{Interface: "A", Language: "python", File: "a.py", Line: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"excluded":["z","a"]`)) || bytes.Index(got, []byte(`"z.rs"`)) > bytes.Index(got, []byte(`"a.py"`)) {
		t.Errorf("the lists were reordered: %s", got)
	}
}

func TestEncodeStrings(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"a control character as \\u00xx", "a\x01b", `"a\u0001b"`},
		{"a line feed and a tab by their short escapes", "a\n\tb", `"a\n\tb"`},
		{"non-ASCII as itself", "Café 名", `"Café 名"`},
		{"less-than as itself", "a<b", `"a<b"`},
		{"greater-than as itself", "a>b", `"a>b"`},
		{"ampersand as itself", "a&b", `"a&b"`},
		{"U+2028 as itself", "a b", "\"a b\""},
		{"U+2029 as itself", "a b", "\"a b\""},
		{"quotation mark and backslash escaped", `a"b\c`, `"a\"b\\c"`},
	} {
		got, err := record(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !bytes.Contains(got, []byte(`"message":`+tc.want+`,`)) {
			t.Errorf("%s: got %s, want the message written %s", tc.name, got, tc.want)
		}
	}
}

func TestEncodeDescriptionNull(t *testing.T) {
	got, err := Encode(&List{Root: ".", Wagons: []Wagon{{Interface: "Bell", Language: "rust", File: "src/lib.rs", Line: 40}}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"wagons":[{"description":null,"file":"src/lib.rs","interface":"Bell","language":"rust","line":40}]`)) {
		t.Errorf("got %s", got)
	}
}

func TestEncodeRefuses(t *testing.T) {
	bad := "a\xffb"
	for _, tc := range []struct {
		name string
		l    *List
		want string
	}{
		{"no list", nil, "no list"},
		{"root not UTF-8", &List{Root: bad}, "UTF-8"},
		{"exclusion not UTF-8", &List{Root: ".", Excluded: []string{bad}}, "UTF-8"},
		{"interface not UTF-8", &List{Root: ".", Wagons: []Wagon{{Interface: bad}}}, "UTF-8"},
		{"description path not UTF-8", &List{Root: ".", Wagons: []Wagon{{Description: &Description{Path: bad}}}}, "UTF-8"},
		{"message not UTF-8", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b", Message: bad}}}, "UTF-8"},
		{"diagnostic with a pointer", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b", Message: "m", Pointer: "/x"}}}, "pointer"},
		{"line without a file", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b", Message: "m", Line: 1}}}, "line without a file"},
		{"column without a line", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b", Message: "m", File: "f", Column: 1}}}, "column without a line"},
		{"negative line", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b", Message: "m", File: "f", Line: -1}}}, "below 1"},
		{"undefined severity", &List{Root: ".", Diagnostics: diag.Diagnostics{{Code: "a.b", Message: "m"}}}, "severity"},
		{"no message", &List{Root: ".", Diagnostics: diag.Diagnostics{{Severity: diag.SeverityError, Code: "a.b"}}}, "message"},
	} {
		got, err := Encode(tc.l)
		if err == nil || got != nil {
			t.Errorf("%s: got %q, %v; want no bytes and an error", tc.name, got, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not mention %q", tc.name, err, tc.want)
		}
		if strings.Contains(tc.want, "UTF-8") && !errors.Is(err, diag.ErrInvalidUTF8) {
			t.Errorf("%s: error %q does not wrap diag.ErrInvalidUTF8", tc.name, err)
		}
	}
}
