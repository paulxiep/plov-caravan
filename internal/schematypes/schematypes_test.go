package schematypes

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type color string

type part struct {
	Size int `json:"size"`
}

type choice struct {
	Name string
	Part *part
	Next *node `json:"next,omitzero"`
}

func (choice) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

type node struct {
	Kind     string           `json:"kind"`
	Color    *color           `json:"color,omitzero"`
	Children []node           `json:"children,omitzero"`
	Parts    map[string]part  `json:"parts,omitzero"`
	Ratio    *float64         `json:"ratio,omitempty"`
	Choices  []choice         `json:"choices,omitzero"`
	Limits   map[string]int64 `json:"limits"`
	Note     string           `json:"-"`
	hidden   int
}

// nodeSchema describes node, with each way to write a map and a type that
// holds itself.
const nodeSchema = `{
	"$ref": "#/$defs/node",
	"$defs": {
		"node": {"type": "object", "additionalProperties": false, "required": ["kind", "limits"], "properties": {
			"kind": {"type": "string", "pattern": "^a"},
			"color": {"enum": ["red", "blue"]},
			"children": {"type": "array", "items": {"$ref": "#/$defs/node"}},
			"parts": {"type": "object", "patternProperties": {"^a": {"$ref": "#/$defs/part"}}},
			"ratio": {"type": "number", "minimum": 0},
			"choices": {"type": "array", "items": {"oneOf": [
				{"type": "string"},
				{"$ref": "#/$defs/part"},
				{"type": "object", "required": ["next"], "properties": {"next": {"$ref": "#/$defs/node"}}}]}},
			"limits": {"type": "object", "propertyNames": {"pattern": "^a"}, "additionalProperties": {"type": "integer"}}
		}},
		"part": {"type": "object", "required": ["size"], "properties": {"size": {"type": "integer"}}}
	}
}`

var colors = map[string][]string{"schematypes.color": {"blue", "red"}}

func compare(t *testing.T, schema string, typ reflect.Type) []string {
	t.Helper()
	ds, err := Compare([]byte(schema), typ, colors)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range ds {
		if d.Detail == "" {
			t.Errorf("%s at %q says nothing", d.Kind, d.Place)
		}
		out = append(out, string(d.Kind)+" "+d.Place)
	}
	return out
}

func TestEqual(t *testing.T) {
	_ = node{}.hidden
	if got := compare(t, nodeSchema, reflect.TypeFor[node]()); got != nil {
		t.Errorf("differences between equal sides: %q", got)
	}
	if got := compare(t, nodeSchema, reflect.TypeFor[*node]()); got != nil {
		t.Errorf("differences through a pointer: %q", got)
	}
}

// TestGoSide compares small Go types with a schema that differs from each in
// one way.
func TestGoSide(t *testing.T) {
	const object = `{"type":"object","properties":{"a":{"type":"integer"}}`
	const optional, required = object + `}`, object + `,"required":["a"]}`
	member := func(schema string) string { return `{"type":"object","properties":{"a":` + schema + `}}` }

	for _, tc := range []struct {
		name, schema string
		t            reflect.Type
		want         []string
	}{
		{"equal, optional", optional, reflect.TypeFor[struct {
			A *int `json:"a,omitzero"`
		}](), nil},
		{"equal, required", required, reflect.TypeFor[struct {
			A int `json:"a"`
		}](), nil},
		{"another name", optional, reflect.TypeFor[struct {
			B *int `json:"b,omitzero"`
		}](), []string{"name a", "name b"}},
		{"no tag", optional, reflect.TypeFor[struct{ A int }](), []string{"name A", "name a"}},
		{"another type", optional, reflect.TypeFor[struct {
			A *string `json:"a,omitzero"`
		}](), []string{"type a"}},
		{"optional in Go only", required, reflect.TypeFor[struct {
			A *int `json:"a,omitzero"`
		}](), []string{"required a"}},
		{"required in Go only", optional, reflect.TypeFor[struct {
			A int `json:"a"`
		}](), []string{"required a"}},
		{"a stated zero is lost", optional, reflect.TypeFor[struct {
			A int `json:"a,omitzero"`
		}](), []string{"absence a"}},
		{"a required member can be nil", required, reflect.TypeFor[struct {
			A *int `json:"a"`
		}](), []string{"absence a"}},
		{"a stated empty list is lost", member(`{"type":"array","items":{"type":"integer"}}`), reflect.TypeFor[struct {
			A []int `json:"a,omitempty"`
		}](), []string{"absence a"}},
		{"an item of another type", member(`{"type":"array","items":{"type":"integer"}}`), reflect.TypeFor[struct {
			A []string `json:"a,omitzero"`
		}](), []string{"type a[]"}},
		{"a map for fixed names", optional, reflect.TypeFor[map[string]int](), []string{"map "}},
		{"fixed names for a map", `{"type":"object","patternProperties":{"^a":{"type":"integer"}}}`, reflect.TypeFor[part](), []string{"map "}},
		{"keys that are not strings", `{"type":"object","patternProperties":{"^1":{"type":"integer"}}}`,
			reflect.TypeFor[map[int]int](), []string{"map "}},
		{"a value of a map", `{"type":"object","patternProperties":{"^a":{"type":"integer"}}}`,
			reflect.TypeFor[map[string]bool](), []string{"type *"}},
		{"a union in Go only", `{"type":"string"}`, reflect.TypeFor[choice](), []string{"union "}},
		{"a union in the schema only", `{"oneOf":[{"type":"string"},{"type":"integer"}]}`, reflect.TypeFor[string](), []string{"union "}},
		{"constants where nothing is listed", `{"type":"string"}`, reflect.TypeFor[color](), []string{"enum ", "enum "}},
		{"listed values and a plain string", `{"enum":["red"]}`, reflect.TypeFor[string](), []string{"enum "}},
		{"a const and a plain string", `{"const":"red"}`, reflect.TypeFor[string](), []string{"const "}},

		{"a type that writes itself", `{"type":"string"}`, reflect.TypeFor[json.RawMessage](), []string{"unsupported "}},
		{"a type that writes itself as text", `{"type":"string"}`, reflect.TypeFor[netip.Addr](), []string{"unsupported "}},
		{"an embedded struct", `{"type":"object","properties":{}}`, reflect.TypeFor[struct{ part }](), []string{"unsupported "}},
		{"a string option", optional, reflect.TypeFor[struct {
			A *int `json:"a,omitzero,string"`
		}](), []string{"unsupported a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compare(t, tc.schema, tc.t); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSchemaSide gives schemas the walk cannot read in full. Each is reported,
// never passed over.
func TestSchemaSide(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		t            reflect.Type
		want         string
	}{
		{"an unknown keyword", `{"type":"string","anyOf":[]}`, reflect.TypeFor[string](), "unsupported "},
		{"no type", `{}`, reflect.TypeFor[string](), "unsupported "},
		{"several types", `{"type":["string","null"]}`, reflect.TypeFor[string](), "unsupported "},
		{"no items", `{"type":"array"}`, reflect.TypeFor[[]string](), "unsupported []"},
		{"listed numbers", `{"type":"integer","enum":[1]}`, reflect.TypeFor[int](), "unsupported "},
		{"a reference to nothing", `{"$ref":"#/$defs/absent"}`, reflect.TypeFor[string](), "unsupported "},
		{"a reference to itself", `{"$ref":"#/$defs/a","$defs":{"a":{"$ref":"#/$defs/a"}}}`, reflect.TypeFor[string](), "unsupported "},
		{"a keyword that differs beside a reference", `{"type":"string","$ref":"#/$defs/a","$defs":{"a":{"type":"integer"}}}`,
			reflect.TypeFor[string](), "unsupported "},
		{"a required member not described", `{"type":"object","properties":{},"required":["a"]}`, reflect.TypeFor[struct{}](), "unsupported a"},
		{"free names and fixed ones", `{"type":"object","properties":{},"additionalProperties":{"type":"string"}}`,
			reflect.TypeFor[map[string]string](), "unsupported "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compare(t, tc.schema, tc.t); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	for _, src := range []string{``, `true`, `{`} {
		if _, err := Compare([]byte(src), reflect.TypeFor[string](), nil); err == nil {
			t.Errorf("%q is taken for a schema", src)
		}
	}
}

func TestConstants(t *testing.T) {
	write := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for name, src := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	dir := write(t, map[string]string{
		"a.go": `package paint
import "example.invalid/other"
type Color string
type Size int
const Red Color = "red"
const (
	Blue = Color("bl" + "ue")
	green Color = "green"
	Plain = "plain"
	Big Size = 1
)
var _ = other.Thing`,
		"b.go":      `package paint; const Pink Color = "pink"`,
		"a_test.go": `package paint; const Gray Color = "gray"`,
		"notes.txt": `no Go`,
	})
	got, err := Constants(dir)
	want := map[string][]string{"paint.Color": {"blue", "green", "pink", "red"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}

	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no Go file":             {map[string]string{"a_test.go": `package a`}, "no Go file"},
		"no Go":                  {map[string]string{"a.go": `package`}, "a.go:1"},
		"a value from elsewhere": {map[string]string{"a.go": "package a\nimport \"example.invalid/other\"\ntype C string\nconst X C = other.X"}, "constant X"},
	} {
		if _, err := Constants(write(t, tc.files)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, tc.want)
		}
	}
	if _, err := Constants(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("a directory that does not exist gives no error")
	}
}
