package golang

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

type headCase struct {
	Name   string     `json:"name"`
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

// TestGoHeads verifies every case in testdata/wagons/go-heads.json against the
// Go recognizer.
func TestGoHeads(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/wagons/go-heads.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []headCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("go-heads.json has no cases")
	}
	lang := Language()
	for _, tc := range cases {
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
}

func TestLanguageMetadata(t *testing.T) {
	lang := Language()
	if lang.Name != "go" {
		t.Errorf("Name = %q, want go", lang.Name)
	}
	if len(lang.Extensions) != 1 || lang.Extensions[0] != ".go" {
		t.Errorf("Extensions = %v, want [.go]", lang.Extensions)
	}
	if len(lang.Except) != 1 || lang.Except[0] != "_test.go" {
		t.Errorf("Except = %v, want [_test.go]", lang.Except)
	}
	if len(lang.ExceptPrefixes) != 2 || lang.ExceptPrefixes[0] != "_" || lang.ExceptPrefixes[1] != "." {
		t.Errorf("ExceptPrefixes = %v, want [_ .]", lang.ExceptPrefixes)
	}
	if lang.ValidName("Billing") {
		t.Error("ValidName should always return false for generated Go files")
	}
}
