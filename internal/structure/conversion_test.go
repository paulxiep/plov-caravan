package structure

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// This file holds the failures of Check to those of another conversion of the
// validator's tree, which is written to be read and shares nothing with it: it
// makes a list for each part of the tree and joins them.

func plainly(e *jsonschema.ValidationError) []Failure {
	at := pointer(e.InstanceLocation)
	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		var out []Failure
		for _, c := range e.Causes {
			out = append(out, plainly(c)...)
		}
		return out
	case *kind.OneOf:
		return plainChoice(e)
	case *kind.AdditionalProperties:
		return plainMembers(at, "additionalProperties", location(e, "additionalProperties"), k.Properties, nil)
	case *kind.Required:
		return plainMembers(at, "required", location(e, "required"), k.Missing, nil)
	case *kind.InvalidJsonValue:
		return []Failure{{Pointer: at, Keyword: "type", Location: location(e, "type")}}
	}
	f := Failure{Pointer: at, Want: want(e.ErrorKind)}
	if path := e.ErrorKind.KeywordPath(); len(path) > 0 {
		f.Keyword = path[0]
	}
	f.Location = location(e, f.Keyword)
	return []Failure{f}
}

func plainMembers(at, keyword, loc string, names, want []string) []Failure {
	var out []Failure
	for _, n := range names {
		out = append(out, Failure{Pointer: at, Keyword: keyword, Location: loc, Member: n, Want: want})
	}
	return out
}

func plainChoice(e *jsonschema.ValidationError) []Failure {
	at, loc := pointer(e.InstanceLocation), location(e, "oneOf")
	failed := Failure{Pointer: at, Keyword: "oneOf", Location: loc}

	var fit []alternative // those of the value's JSON type
	var types []string
	for _, c := range e.Causes {
		a := alternative{err: c}
		a.inspect(c, len(e.InstanceLocation))
		if len(a.types) > 0 {
			types = append(types, a.types...)
			continue
		}
		fit = append(fit, a)
	}
	switch {
	case len(e.Causes) == 0: // the value matches more than one alternative
		return []Failure{failed}
	case len(fit) == 0:
		return []Failure{{Pointer: at, Keyword: "type", Location: loc, Want: set(types)}}
	case len(fit) == 1:
		return plainly(fit[0].err)
	}

	var present []alternative // those whose required members are there
	var names []string
	unknown := slices.Clone(fit[0].unknown)
	for _, a := range fit {
		if len(a.missing) == 0 {
			present = append(present, a)
		}
		// A member another alternative requires is unknown to this one.
		names = append(append(names, a.missing...), a.unknown...)
		here := setOf(a.unknown)
		unknown = slices.DeleteFunc(unknown, func(n string) bool { return !here[n] })
	}
	if len(present) == 1 {
		return plainly(present[0].err)
	}
	nowhere := setOf(unknown)
	names = slices.DeleteFunc(names, func(n string) bool { return nowhere[n] })
	failed.Want = set(names)
	out := plainMembers(at, "additionalProperties", loc, unknown, failed.Want)
	if len(present) > 1 || len(out) == 0 {
		out = append(out, failed)
	}
	return out
}

// checkConversion compares every field of every failure, and whether a list that
// is empty is there.
func checkConversion(t *testing.T, name string, s *Schema, v any) int {
	t.Helper()
	var ve *jsonschema.ValidationError
	if !errors.As(s.compiled.Validate(v), &ve) {
		return 0
	}
	want := plainly(ve)
	if len(want) == 0 {
		want = []Failure{{Location: "#"}}
	}
	slices.SortFunc(want, compare)
	want = slices.CompactFunc(want, func(a, b Failure) bool { return compare(a, b) == 0 })
	got := s.Check(v)
	if !reflect.DeepEqual(got, want) {
		for i := range min(len(got), len(want)) {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Fatalf("%s: failure %d is %#v, want %#v", name, i, got[i], want[i])
			}
		}
		t.Fatalf("%s: %d failures, want %d", name, len(got), len(want))
	}
	return len(got)
}

func TestConversion(t *testing.T) {
	t.Parallel()
	values, failures := 0, 0
	eachBroken(t, func(name string, v any) {
		values++
		failures += checkConversion(t, name, definition(t), v)
	})
	t.Logf("%d wrong values with %d failures", values, failures)

	repeat := func(n int, item any) []any { return slices.Repeat([]any{item}, n) }
	entries := func(n int, entry any) any {
		out := map[string]any{}
		for i := range n {
			out[fmt.Sprint("e", i)] = entry
		}
		v := with(t, "").(map[string]any)
		v["entries"] = out
		return v
	}
	long := map[string]any{strings.Repeat("k", 77): 1}
	several := []any{map[string]any{}, "x", nil, map[string]any{"http": map[string]any{}, "queue": map[string]any{}, "a": 1, "b": 2},
		map[string]any{"cron": map[string]any{"path": "x"}}, map[string]any{"stream": 1, "http": map[string]any{"port": 0}}}
	for name, v := range map[string]any{
		"two missing keys in each item":  entries(64, map[string]any{"uses": repeat(300, map[string]any{})}),
		"one missing key in each item":   entries(64, map[string]any{"uses": repeat(300, map[string]any{"resource": "db"})}),
		"an unknown key in each use":     entries(1, map[string]any{"uses": repeat(2000, long)}),
		"an unknown key in each trigger": entries(1, map[string]any{"triggers": repeat(2000, long)}),
		"triggers of several kinds":      entries(50, map[string]any{"triggers": slices.Repeat(several, 20)}),
		"values of several kinds": entries(50, map[string]any{"path": 1, "language": "Go", "singleton": "x",
			"uses": []any{5, "DB", map[string]any{"resource": "Db", "access": "own"}}}),
	} {
		t.Logf("%s: %d failures", name, checkConversion(t, name, definition(t), v))
	}

	for _, tc := range []struct {
		schema string
		value  any
	}{
		{`false`, "x"},
		{`{"type":"string"}`, struct{}{}},
		{`{"oneOf":[{"type":"string"},{"maxLength":3}]}`, "x"},
		{`{"oneOf":[{"required":["a"]},{"required":["b"]}]}`, map[string]any{}},
		{`{"oneOf":[{"type":"object"},{"type":"object"}],"type":"object"}`, map[string]any{}},
		{`{"allOf":[{"type":["string","null"]},{"enum":["a",1,null]},{"const":2},{"minimum":3},{"multipleOf":2}]}`, json.Number("1")},
		{`{"anyOf":[{"type":"string"},{"minimum":3}],"not":{"type":"number"}}`, json.Number("1")},
		{`{"properties":{"a/b~":{"maxLength":1,"pattern":"^z"}},"additionalProperties":false,"minProperties":3}`, map[string]any{"a/b~": "xy", "c~/d": 1}},
	} {
		s, err := Compile([]byte(tc.schema))
		if err != nil {
			t.Fatal(err)
		}
		if checkConversion(t, tc.schema, s, tc.value) == 0 {
			t.Errorf("%s accepts %v", tc.schema, tc.value)
		}
	}
}
