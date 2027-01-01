package edit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// read makes a tree as a reader does, with json.Number for a number.
func read(t *testing.T, text string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return v
}

const sample = `{"entries": {"api": {"path": "app", "uses": ["db", "files"], "port": 80, "off": null}},
	"a/b": {"c~d": true}, "": 1, "empty": []}`

func TestApply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tree  string
		edits []Edit
		want  string
	}{
		{"no edit", `{"a": 1}`, nil, `{"a": 1}`},
		{"set a value", `{"a": {"b": 1}}`, []Edit{{Action: Set, Pointer: "/a/b", Value: "x"}}, `{"a": {"b": "x"}}`},
		{"set a new member", `{"a": {}}`, []Edit{{Action: Set, Pointer: "/a/b", Value: nil}}, `{"a": {"b": null}}`},
		{"set an item", `{"a": [1, 2]}`, []Edit{{Action: Set, Pointer: "/a/1", Value: true}}, `{"a": [1, true]}`},
		{"set the whole value", `{"a": 1}`, []Edit{{Action: Set, Pointer: "", Value: []any{"x"}}}, `["x"]`},
		{"set escaped names", `{"a/b": {"c~d": 1}}`, []Edit{{Action: Set, Pointer: "/a~1b/c~0d", Value: json.Number("2")}}, `{"a/b": {"c~d": 2}}`},
		{"an escape is read once", `{"~1": 1}`, []Edit{{Action: Remove, Pointer: "/~01"}}, `{}`},
		{"an empty name", `{"": 1, "a": 2}`, []Edit{{Action: Remove, Pointer: "/"}}, `{"a": 2}`},
		{"remove a member", `{"a": {"b": 1, "c": 2}}`, []Edit{{Action: Remove, Pointer: "/a/b"}}, `{"a": {"c": 2}}`},
		{"remove the last member", `{"a": {"b": 1}}`, []Edit{{Action: Remove, Pointer: "/a/b"}}, `{"a": {}}`},
		{"remove an item", `{"a": [1, 2, 3]}`, []Edit{{Action: Remove, Pointer: "/a/1"}}, `{"a": [1, 3]}`},
		{"remove an item of an item", `[[1, 2], 3]`, []Edit{{Action: Remove, Pointer: "/0/0"}}, `[[2], 3]`},
		{"remove an item of the whole value", `[1, 2]`, []Edit{{Action: Remove, Pointer: "/0"}}, `[2]`},
		{"add an item", `{"a": [1]}`, []Edit{{Action: Add, Pointer: "/a", Value: "x"}}, `{"a": [1, "x"]}`},
		{"add to an empty list", `{"a": []}`, []Edit{{Action: Add, Pointer: "/a", Value: "x"}}, `{"a": ["x"]}`},
		{"add to the whole value", `[1]`, []Edit{{Action: Add, Pointer: "", Value: "x"}}, `[1, "x"]`},
		{"add to a list in a list", `[[1]]`, []Edit{{Action: Add, Pointer: "/0", Value: "x"}}, `[[1, "x"]]`},
		{"a chosen value", `{}`, []Edit{Edit{Action: Set, Pointer: "/a", Choose: true}.With("x")}, `{"a": "x"}`},
		{"in order", `{"a": 1}`, []Edit{
			{Action: Remove, Pointer: "/a"},
			{Action: Set, Pointer: "/b", Value: map[string]any{}},
			{Action: Set, Pointer: "/b/c", Value: []any{}},
			{Action: Add, Pointer: "/b/c", Value: "x"},
		}, `{"b": {"c": ["x"]}}`},
	} {
		tree := read(t, tc.tree)
		got, fault := Apply(tree, tc.edits...)
		if fault != nil {
			t.Errorf("%s: %+v (%v)", tc.name, *fault, fault.Reason)
			continue
		}
		if want := read(t, tc.want); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, want)
		}
		if !reflect.DeepEqual(tree, read(t, tc.tree)) {
			t.Errorf("%s: the tree given is now %v", tc.name, tree)
		}
	}
}

func TestApplyFaults(t *testing.T) {
	good := Edit{Action: Set, Pointer: "/new", Value: "x"}
	for _, tc := range []struct {
		name  string
		edits []Edit
		want  Fault
	}{
		{"a parent that is not there", []Edit{{Action: Set, Pointer: "/entries/web/path", Value: "x"}}, Fault{0, "/entries/web", Absent}},
		{"a member that is not there", []Edit{{Action: Remove, Pointer: "/entries/web"}}, Fault{0, "/entries/web", Absent}},
		{"a list that is not there", []Edit{{Action: Add, Pointer: "/entries/api/calls", Value: "x"}}, Fault{0, "/entries/api/calls", Absent}},
		{"into a text", []Edit{{Action: Set, Pointer: "/entries/api/path/x", Value: "x"}}, Fault{0, "/entries/api/path", InScalar}},
		{"into a number", []Edit{{Action: Remove, Pointer: "/entries/api/port/x/y"}}, Fault{0, "/entries/api/port", InScalar}},
		{"into null", []Edit{{Action: Set, Pointer: "/entries/api/off/x", Value: "x"}}, Fault{0, "/entries/api/off", InScalar}},
		{"past the list", []Edit{{Action: Set, Pointer: "/entries/api/uses/2", Value: "x"}}, Fault{0, "/entries/api/uses/2", OutOfRange}},
		{"in an empty list", []Edit{{Action: Remove, Pointer: "/empty/0"}}, Fault{0, "/empty/0", OutOfRange}},
		{"a very large index", []Edit{{Action: Remove, Pointer: "/empty/99999999999999999999999"}}, Fault{0, "/empty/99999999999999999999999", OutOfRange}},
		{"the place after the end", []Edit{{Action: Set, Pointer: "/empty/-", Value: "x"}}, Fault{0, "/empty/-", BadIndex}},
		{"an index with a needless zero", []Edit{{Action: Remove, Pointer: "/entries/api/uses/01"}}, Fault{0, "/entries/api/uses/01", BadIndex}},
		{"an empty index", []Edit{{Action: Remove, Pointer: "/entries/api/uses/"}}, Fault{0, "/entries/api/uses/", BadIndex}},
		{"add to a map", []Edit{{Action: Add, Pointer: "/entries", Value: "x"}}, Fault{0, "/entries", NotList}},
		{"add to a text", []Edit{{Action: Add, Pointer: "/entries/api/path", Value: "x"}}, Fault{0, "/entries/api/path", NotList}},
		{"remove everything", []Edit{{Action: Remove, Pointer: ""}}, Fault{0, "", WholeValue}},
		{"a pointer with no slash", []Edit{{Action: Remove, Pointer: "entries"}}, Fault{0, "entries", BadPointer}},
		{"a bad escape", []Edit{{Action: Remove, Pointer: "/a~2b"}}, Fault{0, "/a~2b", BadPointer}},
		{"an escape cut short", []Edit{{Action: Remove, Pointer: "/a~"}}, Fault{0, "/a~", BadPointer}},
		{"an escape after a lone tilde", []Edit{{Action: Remove, Pointer: "/~~01"}}, Fault{0, "/~~01", BadPointer}},
		{"a value to choose", []Edit{{Action: Set, Pointer: "/new", Value: "x", Choose: true}}, Fault{0, "/new", Unchosen}},
		{"a value of another kind", []Edit{{Action: Set, Pointer: "/new", Value: []any{map[string]any{"n": 3}}}}, Fault{0, "/new", BadValue}},
		{"no action", []Edit{{Pointer: "/new"}}, Fault{0, "/new", BadAction}},
		{"the second edit", []Edit{good, {Action: Remove, Pointer: "/none"}}, Fault{1, "/none", Absent}},
		{"what an earlier edit removed", []Edit{{Action: Remove, Pointer: "/entries"}, {Action: Remove, Pointer: "/entries/api"}}, Fault{1, "/entries", Absent}},
	} {
		tree := read(t, sample)
		got, fault := Apply(tree, tc.edits...)
		if fault == nil || *fault != tc.want {
			t.Errorf("%s: fault %+v, want %+v", tc.name, fault, tc.want)
		}
		if got != nil {
			t.Errorf("%s: a tree came back: %v", tc.name, got)
		}
		if !reflect.DeepEqual(tree, read(t, sample)) {
			t.Errorf("%s: the tree given is now %v", tc.name, tree)
		}
	}
	if _, fault := Apply(map[string]any{"n": 3}); fault == nil || fault.Reason != BadValue {
		t.Errorf("a tree with a Go number: %+v", fault)
	}
}

// The result shares nothing with the tree or with an edit's value: a change to
// either afterwards does not show in it.
func TestApplySharesNothing(t *testing.T) {
	tree := map[string]any{"a": map[string]any{"b": []any{"x"}}}
	value := map[string]any{"c": []any{"y"}}
	got, fault := Apply(tree, Edit{Action: Set, Pointer: "/new", Value: value})
	if fault != nil {
		t.Fatal(fault.Reason)
	}
	tree["a"].(map[string]any)["b"].([]any)[0] = "changed"
	value["c"].([]any)[0] = "changed"
	if want := read(t, `{"a": {"b": ["x"]}, "new": {"c": ["y"]}}`); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTouches(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits []Edit
		want  []Touch
	}{
		{"nothing", nil, nil},
		{"a value replaced", []Edit{{Action: Set, Pointer: "/entries/api/path", Value: "x"}}, []Touch{{"/entries/api/path", false}}},
		{"a null replaced", []Edit{{Action: Set, Pointer: "/entries/api/off", Value: "x"}}, []Touch{{"/entries/api/off", false}}},
		{"a value to choose", []Edit{{Action: Set, Pointer: "/entries/api/path", Choose: true}}, []Touch{{"/entries/api/path", false}}},
		{"a new member", []Edit{{Action: Set, Pointer: "/entries/api/language", Value: "go"}}, []Touch{{"/entries/api", false}}},
		{"a new member of the whole", []Edit{{Action: Set, Pointer: "/new", Value: "x"}}, []Touch{{"", false}}},
		{"a member removed", []Edit{{Action: Remove, Pointer: "/entries/api/port"}}, []Touch{{"/entries/api/port", true}}},
		{"an item removed", []Edit{{Action: Remove, Pointer: "/entries/api/uses/0"}}, []Touch{{"/entries/api/uses/0", false}}},
		{"an item added", []Edit{{Action: Add, Pointer: "/entries/api/uses", Value: "x"}}, []Touch{{"/entries/api/uses", false}}},
		{"escaped names", []Edit{{Action: Remove, Pointer: "/a~1b/c~0d"}}, []Touch{{"/a~1b/c~0d", true}}},
		{"two edits, two parts", []Edit{
			{Action: Remove, Pointer: "/entries/api/port"},
			{Action: Set, Pointer: "/entries/api/path", Value: "x"},
		}, []Touch{{"/entries/api/port", true}, {"/entries/api/path", false}}},
		{"inside what an earlier edit makes", []Edit{
			{Action: Set, Pointer: "/entries/web", Value: map[string]any{}},
			{Action: Set, Pointer: "/entries/web/path", Value: "x"},
		}, []Touch{{"/entries", false}}},
	} {
		tree := read(t, sample)
		if got := Touches(tree, tc.edits...); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
		if !reflect.DeepEqual(tree, read(t, sample)) {
			t.Errorf("%s: the tree given is now %v", tc.name, tree)
		}
	}
}

func TestReasonsHaveWords(t *testing.T) {
	for r := BadAction; r <= BadValue; r++ {
		if strings.HasPrefix(r.String(), "Reason(") {
			t.Errorf("%v has no words", r)
		}
	}
	if Reason(0).String() != "Reason(0)" {
		t.Error("a reason that is none has words")
	}
}

// A frozen value is what it was made of, and stays so whatever is done to that, to a
// copy of it or to a tree it was written to.
func TestFrozen(t *testing.T) {
	for _, text := range []string{`{"b": [1, {"c": null}]}`, `["x", ["y"]]`, `{}`, `[]`} {
		source := read(t, text)
		frozen := Freeze(source)
		spoil := func(v any) {
			switch v := v.(type) {
			case map[string]any:
				for key := range v {
					v[key] = "changed"
				}
				v["new"] = "changed"
			case []any:
				for i := range v {
					v[i] = "changed"
				}
			}
		}
		write := func() any {
			got, fault := Apply(map[string]any{}, Edit{Action: Set, Pointer: "/a", Value: frozen})
			if fault != nil {
				t.Fatalf("%s: %v", text, fault.Reason)
			}
			return got.(map[string]any)["a"]
		}
		spoil(source)
		spoil(frozen.(Frozen).Copy())
		spoil(write())
		want := read(t, text)
		if got := write(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: written, it is %v", text, got)
		}
		if got := frozen.(Frozen).Copy(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: a copy is %v", text, got)
		}
		if again := Freeze(frozen); !reflect.DeepEqual(again, frozen) {
			t.Errorf("%s: frozen again, it is %v", text, again)
		}
		if got, fault := Apply(nil, Edit{Action: Set, Pointer: "", Value: []any{frozen}}); fault != nil || !reflect.DeepEqual(got, []any{want}) {
			t.Errorf("%s: in a list it is %v, %+v", text, got, fault)
		}
	}
	for _, scalar := range []any{nil, "x", true, json.Number("80")} {
		if got := Freeze(scalar); got != scalar {
			t.Errorf("%v: got %v", scalar, got)
		}
	}
	for _, bad := range []any{3, []any{3}, map[string]any{"n": 3}} {
		if _, fault := Apply(nil, Edit{Action: Set, Pointer: "", Value: Freeze(bad)}); fault == nil || fault.Reason != BadValue {
			t.Errorf("%v: %+v", bad, fault)
		}
	}
}
