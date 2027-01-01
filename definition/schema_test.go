package definition

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/internal/schematypes"
	"github.com/paulxiep/caravan/schema"
)

// readConstants returns the constants this package's source declares.
func readConstants(t *testing.T) map[string][]string {
	t.Helper()
	c, err := schematypes.Constants(".")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func compareTypes(t *testing.T, src []byte, constants map[string][]string) []schematypes.Difference {
	t.Helper()
	got, err := schematypes.Compare(src, reflect.TypeFor[Definition](), constants)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTypesMatchSchema(t *testing.T) {
	constants := readConstants(t)
	for _, d := range compareTypes(t, schema.Definition(), constants) {
		t.Error(d)
	}
	values := 0
	for _, v := range constants {
		values += len(v)
	}
	t.Logf("compared with %d constants of %d types", values, len(constants))
}

// TestTypesMatchSchemaControls makes one change at a time to a copy of the
// schema, or to the list of constants, and requires that the comparison
// reports that change and nothing else.
func TestTypesMatchSchemaControls(t *testing.T) {
	type object = map[string]any
	at := func(t *testing.T, node object, names ...string) object {
		t.Helper()
		for _, n := range names {
			next, ok := node[n].(object)
			if !ok {
				t.Fatalf("the schema has no object %q in %q", n, names)
			}
			node = next
		}
		return node
	}
	// list returns the list a node holds under a name.
	list := func(t *testing.T, node object, name string) []any {
		t.Helper()
		l, ok := node[name].([]any)
		if !ok || len(l) == 0 {
			t.Fatalf("the schema has no list %q where the control changes one", name)
		}
		return slices.Clone(l)
	}
	const (
		batch   = "entries.*.triggers[].queue.batch"
		trigger = "entries.*.triggers[]"
	)

	for _, tc := range []struct {
		name   string
		change func(t *testing.T, defs, root object, constants map[string][]string)
		want   []schematypes.Difference
	}{
		{"1 a member renamed",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				p := at(t, defs, "entry", "properties")
				p["lang"] = p["language"]
				delete(p, "language")
			},
			[]schematypes.Difference{
				{Kind: schematypes.Name, Place: "entries.*.lang", Detail: "the schema has the member, definition.Entry does not"},
				{Kind: schematypes.Name, Place: "entries.*.language", Detail: "definition.Entry has the member, the schema does not"}}},
		{"2 a member's type changed",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				at(t, defs, "queueTrigger", "properties", "batch")["type"] = "string"
			},
			[]schematypes.Difference{{Kind: schematypes.Type, Place: batch, Detail: "the schema has string, int is integer"}}},
		{"3 a required member made optional",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				delete(at(t, defs, "target"), "required")
			},
			[]schematypes.Difference{{Kind: schematypes.Required, Place: "targets.*.runtime",
				Detail: "the schema does not require the member, definition.Target always writes it"}}},
		{"4 an optional member made required",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "target")
				n["required"] = append(list(t, n, "required"), "region")
			},
			[]schematypes.Difference{{Kind: schematypes.Required, Place: "targets.*.region",
				Detail: "the schema requires the member, definition.Target may leave it out"}}},
		{"5 a map given fixed names",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "target", "properties", "entries")
				delete(n, "patternProperties")
				n["properties"] = object{"web": object{"type": "string"}}
			},
			[]schematypes.Difference{{Kind: schematypes.Map, Place: "targets.*.entries",
				Detail: "the schema has fixed names, map[string]definition.EntryPlacement leaves them free"}}},
		{"6 a union given an alternative more",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "trigger")
				n["oneOf"] = append(list(t, n, "oneOf"), object{"type": "object", "required": []any{"stream"},
					"properties": object{"stream": object{"type": "object"}}})
			},
			[]schematypes.Difference{{Kind: schematypes.Union, Place: trigger,
				Detail: "the schema has an alternative that is an object with the one member stream, definition.Trigger does not"}}},
		{"6 a union given an alternative fewer",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "trigger")
				l := list(t, n, "oneOf")
				n["oneOf"] = l[:len(l)-1]
			},
			[]schematypes.Difference{{Kind: schematypes.Union, Place: trigger,
				Detail: "definition.Trigger has an alternative that is an object with the one member cron, the schema does not"}}},
		{"7 a listed value added to the schema",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "target", "properties", "runtime")
				n["enum"] = append(list(t, n, "enum"), "other")
			},
			[]schematypes.Difference{{Kind: schematypes.Enum, Place: "targets.*.runtime",
				Detail: `the schema lists "other", definition.Runtime has no such constant`}}},
		{"8 a listed value removed from the schema",
			func(t *testing.T, defs, _ object, _ map[string][]string) {
				n := at(t, defs, "target", "properties", "runtime")
				n["enum"] = list(t, n, "enum")[:1]
			},
			[]schematypes.Difference{{Kind: schematypes.Enum, Place: "targets.*.runtime",
				Detail: `definition.Runtime has the constant "aws", the schema does not list it`}}},
		{"8 a constant the schema does not list",
			func(_ *testing.T, _, _ object, constants map[string][]string) {
				constants["definition.Runtime"] = append(slices.Clone(constants["definition.Runtime"]), "other")
			},
			[]schematypes.Difference{{Kind: schematypes.Enum, Place: "targets.*.runtime",
				Detail: `definition.Runtime has the constant "other", the schema does not list it`}}},
		{"9 a const changed",
			func(t *testing.T, _, root object, _ map[string][]string) {
				at(t, root, "properties", "caravan")["const"] = "0.2"
			},
			[]schematypes.Difference{
				{Kind: schematypes.Const, Place: "caravan", Detail: `definition.Version has the constant "0.1", the schema does not list it`},
				{Kind: schematypes.Const, Place: "caravan", Detail: `the schema lists "0.2", definition.Version has no such constant`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var root object
			if err := json.Unmarshal(schema.Definition(), &root); err != nil {
				t.Fatal(err)
			}
			constants := maps.Clone(readConstants(t))
			tc.change(t, at(t, root, "$defs"), root, constants)
			src, err := json.Marshal(root)
			if err != nil {
				t.Fatal(err)
			}
			got := compareTypes(t, src, constants)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got\n%v\nwant\n%v", got, tc.want)
			}
			t.Logf("reported: %v", got)
		})
	}
}
