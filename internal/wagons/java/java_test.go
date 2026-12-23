package java

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

type headCase struct {
	Name   string     `json:"name"`
	Shows  string     `json:"shows"`
	Source string     `json:"source"`
	Expect headExpect `json:"expect"`
}

type headExpect struct {
	Kind      string `json:"kind"`
	Form      string `json:"form"`
	File      string `json:"file"`
	Interface string `json:"interface"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
}

// TestJavaHeads verifies every case in testdata/wagons/java-heads.json against
// the Java recognizer. A Java generator is tested against the same file.
func TestJavaHeads(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/wagons/java-heads.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []headCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("java-heads.json has no cases")
	}
	lang := Language()
	names := map[string]bool{}
	kinds := map[string]bool{}
	for _, tc := range cases {
		if names[tc.Name] {
			t.Errorf("the name %q is used twice", tc.Name)
		}
		names[tc.Name] = true
		kinds[tc.Expect.Kind] = true
		if strings.TrimSpace(tc.Shows) == "" {
			t.Errorf("%s: no shows line", tc.Name)
		}
		t.Run(tc.Name, func(t *testing.T) {
			f := lang.Recognize([]byte(tc.Source))
			switch tc.Expect.Kind {
			case "none":
				if len(f.Declarations) != 0 || len(f.Findings) != 0 {
					t.Fatalf("got %+v, want empty", f)
				}
			case "wagon", "caller":
				if len(f.Findings) != 0 || len(f.Declarations) != 1 {
					t.Fatalf("got %+v, want 1 declaration and 0 findings", f)
				}
				d := f.Declarations[0]
				wantRole := source.Declares
				if tc.Expect.Kind == "caller" {
					wantRole = source.Calls
				}
				if d.Role != wantRole {
					t.Errorf("role = %v, want %v", d.Role, wantRole)
				}
				if d.Description == nil || *d.Description != tc.Expect.File {
					t.Errorf("description = %v, want %q", d.Description, tc.Expect.File)
				}
				if d.Name != tc.Expect.Interface {
					t.Errorf("interface = %q, want %q", d.Name, tc.Expect.Interface)
				}
				if d.Generated == nil || d.Generated.Version != tc.Expect.Version || d.Generated.Digest != tc.Expect.Digest {
					t.Errorf("generated = %+v, want {%q %q}", d.Generated, tc.Expect.Version, tc.Expect.Digest)
				}
				if len(d.Markers) != 1 || d.Markers[0].Line != tc.Expect.Line || d.Markers[0].Column != tc.Expect.Column {
					t.Errorf("markers = %+v, want line %d col %d", d.Markers, tc.Expect.Line, tc.Expect.Column)
				}
				if tc.Expect.Form != "java" {
					t.Errorf("a %s vector must have the form java, not %q", tc.Expect.Kind, tc.Expect.Form)
				}
			default:
				wantCode := "wagons." + tc.Expect.Kind
				if len(f.Declarations) != 0 || len(f.Findings) != 1 {
					t.Fatalf("got %+v, want 1 finding (%s) and 0 declarations", f, wantCode)
				}
				x := f.Findings[0]
				if x.Code != wantCode {
					t.Errorf("code = %q, want %q (msg: %s)", x.Code, wantCode, x.Message)
				}
				if x.Line != tc.Expect.Line || x.Column != tc.Expect.Column {
					t.Errorf("pos = %d:%d, want %d:%d", x.Line, x.Column, tc.Expect.Line, tc.Expect.Column)
				}
				if x.Code == "wagons.marker-not-listed" && x.Severity != diag.SeverityWarning {
					t.Errorf("severity = %q, want warning", x.Severity)
				}
			}
		})
	}
	// The vectors cover every kind of result the rule has.
	for _, k := range []string{"none", "wagon", "caller", "source-malformed", "marker-not-listed", "marker-malformed", "marker-not-literal"} {
		if !kinds[k] {
			t.Errorf("no vector of kind %q", k)
		}
	}
}

func TestLanguageMetadata(t *testing.T) {
	lang := Language()
	if lang.Name != "java" {
		t.Errorf("Name = %q, want java", lang.Name)
	}
	if len(lang.Extensions) != 1 || lang.Extensions[0] != ".java" {
		t.Errorf("Extensions = %v, want [.java]", lang.Extensions)
	}
	if len(lang.Except) != 0 || len(lang.ExceptPrefixes) != 0 {
		t.Errorf("Except = %v, ExceptPrefixes = %v, want none", lang.Except, lang.ExceptPrefixes)
	}
	if lang.ValidName("Billing") {
		t.Error("ValidName should always return false for generated Java files")
	}
}

func head(args string) string {
	return "package p;\n@caravan.rpc.generated.Wagon({" + args + "})\n"
}

// TestBytesThatAreNotUTF8 covers what a JSON vector cannot hold: a source whose
// bytes are not UTF-8. Inside an argument it makes the argument not a literal;
// elsewhere, in a comment, it changes nothing.
func TestBytesThatAreNotUTF8(t *testing.T) {
	lang := Language()
	for _, tc := range []struct {
		name, src, code string
		line, col       int
	}{
		{"in a string", head("\"java\", \"\xe9.interface.json\", \"A\", \"1.0.0\", \"sha256:00\""), "wagons.marker-not-literal", 2, 1},
		{"a lone surrogate encoding", head("\"java\", \"\xed\xa0\x80.interface.json\", \"A\", \"1.0.0\", \"sha256:00\""), "wagons.marker-not-literal", 2, 1},
		{"a truncated sequence at the end of a string", head("\"java\", \"a\xe2\x82\", \"A\", \"1.0.0\", \"sha256:00\""), "wagons.marker-not-literal", 2, 1},
		{"in a comment", "// caf\xe9 caravan.rpc.generated.\n" + head("\"java\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\""), "", 3, 1},
		{"U+FFFD itself is valid", head("\"java\", \"\xef\xbf\xbd.interface.json\", \"A\", \"1.0.0\", \"sha256:00\""), "", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := lang.Recognize([]byte(tc.src))
			if tc.code == "" {
				if len(f.Findings) != 0 || len(f.Declarations) != 1 {
					t.Fatalf("got %+v, want one declaration", f)
				}
				if m := f.Declarations[0].Markers[0]; m.Line != tc.line || m.Column != tc.col {
					t.Errorf("marker at %d:%d, want %d:%d", m.Line, m.Column, tc.line, tc.col)
				}
				return
			}
			if len(f.Declarations) != 0 || len(f.Findings) != 1 || f.Findings[0].Code != tc.code {
				t.Fatalf("got %+v, want one %s", f, tc.code)
			}
			if x := f.Findings[0]; x.Line != tc.line || x.Column != tc.col {
				t.Errorf("finding at %d:%d, want %d:%d", x.Line, x.Column, tc.line, tc.col)
			}
		})
	}
}

// TestDecode is the table of what a Java string literal's body means.
func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		body, want string
		ok         bool
	}{
		{``, "", true},
		{`plain`, "plain", true},
		{`\b\s\t\n\f\r\"\'\\`, "\b \t\n\f\r\"'\\", true},
		{`\0`, "\x00", true},
		{`\7`, "\a", true},
		{`\77`, "?", true},
		{`\101`, "A", true},
		{`\377`, "\u00ff", true},
		{`\351`, "\u00e9", true},
		{`\1234`, "S4", true},
		{`\400`, " 0", true},
		{`\777`, "?7", true},
		{`\477`, "'7", true},
		{`\0377`, "\x1f7", true},
		{`\18`, "\x018", true},
		{"caf\xc3\xa9", "caf\u00e9", true},
		{`\8`, "", false},
		{`\9`, "", false},
		{`\q`, "", false},
		{`\a`, "", false},
		{`\x41`, "", false},
		{`\u0041`, "", false},
		{`\\u0041`, "", false},
		{`a\u`, "", false},
		{`\`, "", false},
		{"\xff", "", false},
	} {
		got := decode([]byte(tc.body))
		if got.valid != tc.ok || got.value != tc.want {
			t.Errorf("decode(%q) = %+v, want {%q %v}", tc.body, got, tc.want, tc.ok)
		}
	}
}
