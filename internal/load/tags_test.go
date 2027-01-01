package load

import (
	"slices"
	"testing"
)

// TestRemovingTag: a member whose value has the tag that a caller names wins over no
// other, and is given all the same. Without such a tag every member counts, which is how a
// definition is read.
func TestRemovingTag(t *testing.T) {
	t.Parallel()
	const anchors = "x: [&three {k: 3}, &gone {k: !reset 4}, &both {<<: *three , k: !reset 5}, &tag !reset 6]\nv: "
	for value, want := range map[string]struct{ removing, plain []string }{
		"{k: !reset 1}":                          {[]string{"!1"}, []string{"!1"}},
		"{<<: *three , k: !reset 1}":             {[]string{"!1", "3"}, []string{"!1"}},
		"{k: !reset 1, <<: *three }":             {[]string{"!1", "3"}, []string{"!1"}},
		"{k: *tag , <<: *three }":                {[]string{"!6", "3"}, []string{"!6"}},
		"{<<: *three , k: 1}":                    {[]string{"1"}, []string{"1"}},
		"{<<: *three , k: !override 1}":          {[]string{"1"}, []string{"1"}},
		"{<<: *gone }":                           {[]string{"!4"}, []string{"!4"}},
		"{<<: *gone , k: 1}":                     {[]string{"1"}, []string{"1"}},
		"{<<: *gone , k: !reset 1}":              {[]string{"!1"}, []string{"!1"}},
		"{<<: [*gone , *three ]}":                {[]string{"!4", "3"}, []string{"!4"}},
		"{<<: [*three , *gone ]}":                {[]string{"3"}, []string{"3"}},
		"{<<: [*gone , *both , *three ]}":        {[]string{"!4", "3"}, []string{"!4"}},
		"{<<: *both }":                           {[]string{"!5", "3"}, []string{"!5"}},
		"{<<: *both , k: 1}":                     {[]string{"1"}, []string{"1"}},
		"{<<: {<<: {k: 7}, k: !reset 8}}":        {[]string{"!8", "7"}, []string{"!8"}},
		"{<<: [{k: !reset 8}, {k: 7}, {k: 9}]}":  {[]string{"!8", "7"}, []string{"!8"}},
		"{<<: [{k: !reset 8}, {k: !reset 7}]}":   {[]string{"!8"}, []string{"!8"}},
		"!override {<<: *three , k: !reset 1}":   {[]string{"!1", "3"}, []string{"!1"}},
		"{<<: *three , k: !other 1}":             {[]string{"1"}, []string{"1"}},
		"{<<: {k: 7}, j: !reset 1, k: !reset 1}": {[]string{"!1", "7"}, []string{"!1"}},
	} {
		for removes, want := range map[WrittenTag][]string{TagReset: want.removing, TagNone: want.plain} {
			w, root, ok := ReadWritten([]byte(anchors+value+"\n"), removes)
			if !ok {
				t.Fatalf("%s: %+v", value, w.Faults())
			}
			var got []string
			for _, m := range root.Members()[1].Part.Members() {
				switch {
				case m.Name != "k":
				case m.Part.Tag() == TagReset:
					got = append(got, "!"+m.Part.Text())
				default:
					got = append(got, m.Part.Text())
				}
			}
			if faults := w.Faults(); len(faults) > 0 || !slices.Equal(got, want) {
				t.Errorf("%s, removing %d: %q and not %q, %+v", value, removes, got, want, faults)
			}
		}
	}
	// A key written twice is a fault, whatever the tag of either.
	for _, value := range []string{"{k: !reset 1, k: 2}", "{k: 1, k: !reset 2}"} {
		w, root, _ := ReadWritten([]byte(value), TagReset)
		root.Members()
		if faults := w.Faults(); len(faults) != 1 || faults[0].Kind != FaultRepeatedKey {
			t.Errorf("%s: %+v", value, faults)
		}
	}
}

// TestInside goes by the way a part is reached, and not by where its text stands.
func TestInside(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"{a: {b: 1}}":                                 false,
		"{a: {b: !override 1}}":                       false,
		"{a: !override {b: 1}}":                       true,
		"!override {a: {b: 1}}":                       true,
		"{a: !reset {b: 1}}":                          false,
		"{a: !override [1]}":                          true,
		"{a: &o !override {b: 1}}":                    true,
		"{x: &o !override {b: 1}, a: *o }":            true,
		"{x: &n 1, a: !override {b: *n }}":            true,
		"{x: !override {y: &n 1}, a: {b: *n }}":       false,
		"{x: &d {b: 1}, a: !override {<<: *d }}":      true,
		"{x: !override {y: &d {b: 1}}, a: {<<: *d }}": false,
	} {
		w, root, ok := ReadWritten([]byte(text), TagReset)
		if !ok {
			t.Fatalf("%s: %+v", text, w.Faults())
		}
		members := root.Members()
		a := members[len(members)-1].Part
		if a.Kind() == WrittenList {
			a = a.Items()[0]
		} else {
			a = a.Members()[0].Part
		}
		if got := a.Inside(TagOverride); got != want {
			t.Errorf("%s: %t", text, got)
		}
	}
}
