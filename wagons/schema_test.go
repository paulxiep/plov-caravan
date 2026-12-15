package wagons

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// The drift test compares what Encode writes with schema/wagons.json: at every
// level, the member names, which members are always present, and each value's
// JSON type. It reads the schema as data; it does not validate.

type schemaDoc struct {
	defs map[string]any
}

func (s schemaDoc) resolve(t *testing.T, n map[string]any) map[string]any {
	t.Helper()
	ref, ok := n["$ref"].(string)
	if !ok {
		return n
	}
	name, ok := strings.CutPrefix(ref, "#/$defs/")
	def, found := s.defs[name].(map[string]any)
	if !ok || !found {
		t.Fatalf("the schema refers to %q, which it does not define", ref)
	}
	return s.resolve(t, def)
}

// types returns the JSON types a schema node admits; empty when it says none.
func (s schemaDoc) types(t *testing.T, n map[string]any) map[string]bool {
	n = s.resolve(t, n)
	out := map[string]bool{}
	if ty, ok := n["type"].(string); ok {
		out[ty] = true
	}
	if c, ok := n["const"]; ok {
		out[jsonType(c)] = true
	}
	for _, v := range list(n["enum"]) {
		out[jsonType(v)] = true
	}
	for _, alt := range list(n["anyOf"]) {
		for k := range s.types(t, alt.(map[string]any)) {
			out[k] = true
		}
	}
	if len(out) == 0 {
		for _, part := range list(n["allOf"]) {
			for k := range s.types(t, part.(map[string]any)) {
				out[k] = true
			}
		}
	}
	return out
}

// object returns the object form of a node: its properties and required
// members. For anyOf it is the alternative that is an object.
func (s schemaDoc) object(t *testing.T, n map[string]any) (map[string]any, []string) {
	n = s.resolve(t, n)
	for _, alt := range list(n["anyOf"]) {
		if a := s.resolve(t, alt.(map[string]any)); s.types(t, a)["object"] {
			return s.object(t, a)
		}
	}
	props, _ := n["properties"].(map[string]any)
	var req []string
	for _, r := range list(n["required"]) {
		req = append(req, r.(string))
	}
	return props, req
}

func (s schemaDoc) items(t *testing.T, n map[string]any) map[string]any {
	n = s.resolve(t, n)
	it, ok := n["items"].(map[string]any)
	if !ok {
		t.Fatalf("an array in the schema has no items")
	}
	return it
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		if strings.ContainsAny(x.String(), ".eE") {
			return "number"
		}
		return "integer"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func keys(m map[string]any) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	slices.Sort(k)
	return k
}

// compare walks value against node. With full, every object must have exactly
// the schema's properties; otherwise exactly its required members.
func (s schemaDoc) compare(t *testing.T, path string, node map[string]any, value any, full bool) {
	t.Helper()
	types := s.types(t, node)
	if got := jsonType(value); !types[got] {
		t.Errorf("%s: Encode writes %s, the schema admits %v", path, got, keys(boolMap(types)))
		return
	}
	switch v := value.(type) {
	case map[string]any:
		props, req := s.object(t, node)
		want := req
		if full {
			want = keys(props)
		}
		slices.Sort(want)
		if got := keys(v); !slices.Equal(got, want) {
			what := "required members"
			if full {
				what = "properties"
			}
			t.Errorf("%s: Encode writes members %v, the schema's %s are %v", path, got, what, want)
		}
		for k, x := range v {
			if p, ok := props[k].(map[string]any); ok {
				s.compare(t, path+"."+k, p, x, full)
			}
		}
	case []any:
		it := s.items(t, node)
		for _, x := range v {
			s.compare(t, path+"[]", it, x, full)
		}
	}
}

func boolMap(m map[string]bool) map[string]any {
	out := map[string]any{}
	for k := range m {
		out[k] = true
	}
	return out
}

// everyField fails when a field of v (a struct) holds its zero value, so a
// field added to a type must be given a value here and so be written.
func everyField(t *testing.T, v any, except ...string) {
	t.Helper()
	rv := reflect.ValueOf(v)
	for i := range rv.NumField() {
		f := rv.Type().Field(i)
		if !slices.Contains(except, f.Name) && rv.Field(i).IsZero() {
			t.Errorf("the drift test sets no value for %s.%s", rv.Type().Name(), f.Name)
		}
	}
}

func TestEncodingMatchesSchema(t *testing.T) {
	raw, err := os.ReadFile("../schema/wagons.json")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	defs, _ := root["$defs"].(map[string]any)
	s := schemaDoc{defs: defs}

	desc := &Description{Path: "a/sample.interface.json", Version: "1.0.0", Digest: "sha256:" + strings.Repeat("0", 64)}
	full := diag.Diagnostic{
		Severity: diag.SeverityError, Code: "wagons.name-invalid", File: "a.py", Line: 2, Column: 3,
		Message: "m", Hint: "h",
	}
	described := Wagon{Interface: "Sample", Language: "python", File: "a.py", Line: 1, Description: desc}
	everyField(t, *desc)
	everyField(t, described)
	everyField(t, full, "Pointer") // the record has no pointer: Encode refuses one
	fullList := List{
		Root:        "app",
		Excluded:    []string{"vendor"},
		Wagons:      []Wagon{described, {Interface: "Bell", Language: "rust", File: "b.rs", Line: 1}},
		Diagnostics: diag.Diagnostics{full},
	}
	everyField(t, fullList)
	minimal := List{
		Root:        ".",
		Wagons:      []Wagon{described},
		Diagnostics: diag.Diagnostics{{Severity: diag.SeverityWarning, Code: "wagons.marker-not-listed", Message: "m"}},
	}

	for _, tc := range []struct {
		name string
		l    List
		full bool
	}{
		{"every member present: the schema's properties", fullList, true},
		{"every optional member absent: the schema's required members", minimal, false},
	} {
		b, err := Encode(&tc.l)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		t.Run(tc.name, func(t *testing.T) { s.compare(t, "record", root, v, tc.full) })
	}
}
