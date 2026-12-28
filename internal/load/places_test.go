package load

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// TestPlain names the parts of a text that are not plain. A pointer by itself stands
// for the value and the key, and one after the word key for the key only: where a
// value is not plain, its key is not either. Every other part is plain.
func TestPlain(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		not  []string
	}{
		"nothing of the kind":           {"a: 1\nb: 1\nc: {a: [1]}\n", nil},
		"JSON":                          {`{"a": {"x": 1}, "b": [{"x": 1}], "<<": {"x": 1}, "&c": "*c"}`, nil},
		"an anchor that nothing uses":   {"a: {b: &x 1, c: 2}\nd: 1\n", []string{"", "/a", "/a/b"}},
		"an anchor beside a part":       {`{path: &x "8080", language: Python}`, []string{"", "/path"}},
		"an anchor above a part":        {"a: &a {b: {c: [1]}}\nd: {b: 1}\n", []string{"", "/a", "/a/b", "/a/b/c", "/a/b/c/0"}},
		"an anchor before nothing":      {"a: &x\nb: 1\n", []string{"", "/a"}},
		"an alias":                      {"a: &x 1\nb: [*x, 1]\nc: 1\n", []string{"", "/a", "/b", "/b/0"}},
		"what an alias brings in":       {"a: &a {b: 1}\nc: {d: *a}\n", []string{"", "/a", "/a/b", "/c", "/c/d", "/c/d/b"}},
		"an item of an aliased list":    {"a: &a [{b: {}, c: {}}, {}]\nd: *a\n", []string{"", "/a", "/a/0", "/a/0/b", "/a/0/c", "/a/1", "/d", "/d/0", "/d/0/b", "/d/0/c", "/d/1"}},
		"an item beside an anchor":      {"a: [&x {b: {}}, {c: {}}]\n", []string{"", "/a", "/a/0", "/a/0/b"}},
		"what a merge key brings in":    {"a: {<<: {b: {c: 1}}, d: {e: 1}}\nf: 1\n", []string{"", "/a", "/a/b", "/a/b/c", "key /a/d"}},
		"a list in a merge key":         {"a: {<<: [{b: 1}, {c: 1}], d: 1}\n", []string{"", "/a", "/a/b", "/a/c", "key /a/d"}},
		"a merge key that adds nothing": {"a: {<<: {}, d: {e: 1}}\nf: 1\n", []string{"", "/a", "key /a/d"}},
		"a merged map":                  {"a: &a {b: 1}\nc: {<<: *a}\n", []string{"", "/a", "/a/b", "/c", "/c/b"}},
		"a member that wins":            {"a: &a {b: 1}\nc: {<<: *a, b: 2}\n", []string{"", "/a", "/a/b", "/c", "key /c/b"}},
		"an anchored key":               {"a: {&k b: {c: 1}, d: 1}\n", []string{"", "/a", "key /a/b"}},
		"an alias as a key":             {"a: &k x\nc: {*k : {d: 1}, e: 1}\n", []string{"", "/a", "/c", "key /c/x"}},
		// A map, its first key and their anchors start at one place.
		"an anchor of a map":             {"a:\n  &m\n  b: 1\n  c: 1\n", []string{"", "/a", "/a/b", "/a/c"}},
		"an anchor of its first key":     {"a:\n  &m b: 1\n  c: 1\n", []string{"", "/a", "key /a/b"}},
		"a << in quotes":                 {"a: {\"<<\": {b: 1}, c: 1}\n'<<': 1\n", nil},
		"a << as an alias":               {"a: &a <<\nb: {*a : {c: 1}, d: 1}\n", []string{"", "/a", "/b", "key /b/<<"}},
		"an alias in a member that lost": {"a: &a 1\nb: {<<: {c: *a}, c: 1}\n", []string{"", "/a", "/b", "key /b/c"}},
		"characters a pointer escapes":   {"a/~: {b/~: &x 1, c: 1}\n", []string{"", "/a~1~0", "/a~1~0/b~1~0"}},
	} {
		res, found := Read("", []byte(tc.text))
		if len(found) > 0 {
			t.Fatalf("%s: %v", name, found)
		}
		var not []string
		for pointer := range res.Places.All() {
			value, key := res.Places.Plain(pointer, false), res.Places.Plain(pointer, true)
			switch {
			case !value && !key:
				not = append(not, pointer)
			case value && !key:
				not = append(not, "key "+pointer)
			case !value:
				t.Errorf("%s: the value at %q is not plain and its key is", name, pointer)
			}
		}
		slices.Sort(not)
		slices.Sort(tc.not)
		if !slices.Equal(not, tc.not) {
			t.Errorf("%s: %q, want %q", name, not, tc.not)
		}
	}
}

func TestPlainOfNothing(t *testing.T) {
	res, _ := Read("", []byte(`{"a": [1]}`))
	for _, onKey := range []bool{false, true} {
		for _, pointer := range []string{"a", "/b", "/a/1", "/a/0/0", "/"} {
			if res.Places.Plain(pointer, onKey) {
				t.Errorf("%q, %v: plain", pointer, onKey)
			}
		}
		if (Places{}).Plain("", onKey) {
			t.Error("the zero Places has a plain part")
		}
	}
}

// TestOwn names the parts of a text whose text is not their own, as TestPlain does for
// what is not plain. Here a value can be shared under a key that is not.
func TestOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		not  []string
	}{
		"nothing of the kind":                {"a: 1\nb: {c: [1]}\n", nil},
		"JSON":                               {`{"a": {"x": 1}, "<<": {"x": 1}, "&c": "*c"}`, nil},
		"an anchor":                          {"a: {b: &x 1, c: 2}\n", []string{"value /a/b"}},
		"an anchor of a map, at its place":   {"a: &a {b: {c: [1]}}\nd: 1\n", []string{"value /a", "/a/b", "/a/b/c", "value /a/b/c/0"}},
		"an alias far below a name":          {"a: &x 1\napi: {b: {c: *x, d: 1}}\n", []string{"value /a", "value /api/b/c"}},
		"what an alias brings in":            {"a: &a {b: 1}\nc: {d: *a}\n", []string{"value /a", "/a/b", "value /c/d", "/c/d/b"}},
		"what a merge key brings in":         {"a: {<<: {b: {c: 1}}, d: {e: 1}}\n", []string{"/a/b", "/a/b/c"}},
		"a member that wins":                 {"a: &a {b: 1}\nc: {<<: *a, b: 2}\n", []string{"value /a", "/a/b"}},
		"a key with an anchor, and as alias": {"a: {&k b: 1}\nc: {*k : 1}\n", []string{"key /a/b", "key /c/b"}},
		"an alias as an item":                {"a: &x 1\nb: [*x, 1]\n", []string{"value /a", "value /b/0"}},
	} {
		res, found := Read("", []byte(tc.text))
		if len(found) > 0 {
			t.Fatalf("%s: %v", name, found)
		}
		var not []string
		for pointer := range res.Places.All() {
			value, key := res.Places.Own(pointer, false), res.Places.Own(pointer, true)
			switch {
			case !value && !key:
				not = append(not, pointer)
			case !key:
				not = append(not, "key "+pointer)
			case !value:
				not = append(not, "value "+pointer)
			}
			for _, onKey := range []bool{false, true} {
				if res.Places.Plain(pointer, onKey) && !res.Places.Own(pointer, onKey) {
					t.Errorf("%s: %q, %v is plain and not its own", name, pointer, onKey)
				}
			}
		}
		slices.Sort(not)
		slices.Sort(tc.not)
		if !slices.Equal(not, tc.not) {
			t.Errorf("%s: %q, want %q", name, not, tc.not)
		}
	}
	res, _ := Read("", []byte(`{"a": [1]}`))
	for _, pointer := range []string{"a", "/b", "/a/1", "/a/0/0", "/"} {
		if res.Places.Own(pointer, false) || res.Places.Own(pointer, true) || (Places{}).Own(pointer, true) {
			t.Errorf("%q: its own, and there is none", pointer)
		}
	}
}

// TestOwnIsNotPlain: an entry with one alias below it keeps its name in the message and
// the pointer, and no edit is told. The answer for an edit does not do for this: with
// it, the name would be withheld.
func TestOwnIsNotPlain(t *testing.T) {
	text := []byte("caravan: \"0.1\"\nname: shop\nentries: { Api: { path: &p ./api }, web: { path: *p } }\ntargets: { local: { runtime: docker-compose } }\n")
	_, found := Definition("", text)
	if len(found) != 1 || found[0].Pointer != "/entries/Api" || !strings.HasPrefix(found[0].Message, `"Api" cannot be`) || !strings.HasSuffix(found[0].Hint, display.EditReachesFurther) || strings.Contains(found[0].Hint, `write "api"`) {
		t.Errorf("%+v", found)
	}
	read, _ := Read("", text)
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	report := schema.Diagnose(read.Tree, structure.Given{Plain: read.Places.Plain, View: display.Written(read.Places.Plain)})
	if f := report.Finding(0); f.Pointer != "/entries" || strings.Contains(f.Message, "Api") || f.Exact != "/entries/Api" {
		t.Errorf("with the answer for an edit: %+v", f)
	}
}

// TestPlainEdits makes the edits that Plain is about in the text of every YAML file
// that is read, and in one made for it. Another scalar for a plain one, and another
// name for a plain key, must change that part of the value and nothing else.
func TestPlainEdits(t *testing.T) {
	texts := map[string][]byte{"made": []byte(`a: &a {p: 1, q: &q [x, *n], r: {s: 1}}
n: &m 5
b:
  <<: *a
  r: {s: 2}
  own: 3
c: {<<: [*a, {t: 1, u: {v: 1}}], w: {x: 1}}
d: {&k key: 1, other: 2, "<<": 1}
e: {*k : 1, z: 1}
f: [1, *q, {g: 1, h: *a}, 'one', "two"]
`)}
	texts["made"] = []byte("n0: &n 5\n" + string(texts["made"]))
	for name, data := range fixtures(t) {
		if filepath.Ext(name) == ".yaml" {
			texts[name] = data
		}
	}
	values, keys, tied := 0, 0, 0
	for name, data := range texts {
		res, found := Read("", data)
		if len(found) > 0 || json.Valid(data) {
			continue
		}
		data = []byte(strings.TrimPrefix(string(data), byteOrderMark))
		var document yaml.Node
		if err := yaml.Unmarshal(data, &document); err != nil {
			t.Fatal(name, err)
		}
		lines := newText(data)
		// edited reads the text with another word in place of a scalar. It returns
		// false for a scalar that is not written as its value, such as one with escapes.
		edited := func(n *yaml.Node, word string) (any, bool) {
			at := lines.offset(n.Line, n.Column)
			written := n.Value
			if n.Style&yaml.DoubleQuotedStyle != 0 {
				written = `"` + n.Value + `"`
			} else if n.Style&yaml.SingleQuotedStyle != 0 {
				written = "'" + n.Value + "'"
			}
			if n.Kind != yaml.ScalarNode || written == "" || !strings.HasPrefix(string(data[at:]), written) {
				return nil, false
			}
			text := string(data[:at]) + word + string(data[at+len(written):])
			r := &reading{} // Read would judge the version too
			after, _, _ := r.read([]byte(text))
			if len(r.found) > 0 {
				t.Errorf("%s: %+v in\n%s", name, r.found, text)
			}
			return after, true
		}
		var visit func(n *yaml.Node, path []string)
		visit = func(n *yaml.Node, path []string) {
			at := pointer(path)
			if !res.Places.Plain(at, false) {
				tied++
			} else if after, ok := edited(n, "another"); ok {
				values++
				if want := with(res.Tree, path, func(object map[string]any, key string) { object[key] = "another" }, "another"); !reflect.DeepEqual(after, want) {
					t.Errorf("%s: another value at %q gives %v, want %v", name, at, after, want)
				}
			}
			for i, c := range n.Content {
				if n.Kind == yaml.SequenceNode {
					visit(c, append(slices.Clip(path), fmt.Sprint(i)))
				} else if k := n.Content[i-i%2]; i%2 == 1 && !(k.Value == mergeKey && k.Style == 0) {
					inside := append(slices.Clip(path), target(k).Value)
					visit(c, inside)
					if !res.Places.Plain(pointer(inside), true) {
						tied++
					} else if after, ok := edited(k, "another"); ok {
						keys++
						rename := func(object map[string]any, key string) {
							object["another"] = object[key]
							delete(object, key)
						}
						if want := with(res.Tree, inside, rename, nil); !reflect.DeepEqual(after, want) {
							t.Errorf("%s: another key at %q gives %v, want %v", name, pointer(inside), after, want)
						}
					}
				}
			}
		}
		visit(document.Content[0], nil)
	}
	t.Logf("%d texts: %d values and %d keys changed, %d not plain", len(texts), values, keys, tied)
	if values < 100 || keys < 100 || tied < 50 {
		t.Error("too few for a test")
	}
}

// with returns a copy of a value with a change to the member a path names. An item
// of a list becomes the value given.
func with(v any, path []string, change func(object map[string]any, key string), item any) any {
	switch v := v.(type) {
	case map[string]any:
		out := maps.Clone(v)
		if len(path) == 1 {
			change(out, path[0])
		} else {
			out[path[0]] = with(v[path[0]], path[1:], change, item)
		}
		return out
	case []any:
		out := slices.Clone(v)
		for i := range out {
			if fmt.Sprint(i) == path[0] {
				if len(path) == 1 {
					out[i] = item
				} else {
					out[i] = with(v[i], path[1:], change, item)
				}
			}
		}
		return out
	}
	return v
}
