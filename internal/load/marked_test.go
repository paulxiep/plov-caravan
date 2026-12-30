package load

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/structure"
)

// MarkedText is a text of a file with markers in it, for the tests of the public call, which
// stand outside this package.
type MarkedText struct {
	Name, Text string
	never      []int // the markers that may not be said of the text as it is
	pointer    string
	placed     bool
}

// Said returns the markers that may not be said of the text and are, in what is said.
func (m MarkedText) Said(message, hint, pointer string) []string {
	var d diag.Diagnostic
	d.Message, d.Hint, d.Pointer = message, hint, pointer
	return leaked(d, m.never)
}

// Above returns the pointer that every finding of the text has, unless it is about the whole
// file, and whether there is one such pointer.
func (m MarkedText) Above() (string, bool) { return m.pointer, m.placed }

// MarkedDefinitions returns the definitions that the schema refuses, with their markers, in
// the ways in which TestWhatIsShown writes them.
func MarkedDefinitions(t *testing.T) []MarkedText {
	t.Helper()
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	var out []MarkedText
	refused := refusedDefinitions(t)
	for _, name := range slices.Sorted(maps.Keys(refused)) {
		m := &marking{t: t, schema: schema, tree: refused[name], keys: map[string]int{}, values: map[string]int{}}
		m.branches, m.codes = branches(schema, m.tree), codesOf(schema, m.tree)
		m.mark(nil)
		add := func(form, text string, never []int) {
			out = append(out, MarkedText{Name: name + ", " + form, Text: text, never: never})
		}
		var closed, shared []int
		for place, n := range m.keys {
			if path := tokens(place); len(path) > 1 {
				shared = append(shared, n)
				if path[0] == "secrets" && len(path) > 2 {
					closed = append(closed, n)
				}
			}
		}
		for place, n := range m.values {
			shared = append(shared, n)
			if tokens(place)[0] == "secrets" {
				closed = append(closed, n)
			}
		}
		add("as it is", written(m.tree, nil, ""), closed)
		i := 0
		anchor := func(value string) string { i++; return fmt.Sprintf("&s%d %s", i, value) }
		add("anchored", written(m.tree, func(key, value string) string {
			if key == "caravan" {
				return value
			}
			return anchor(value)
		}, ""), shared)
		add("merged", written(m.tree, func(key, value string) string {
			switch {
			case key == "caravan":
				return value
			case value[0] == '{' && value != "{}":
				return "{<<: " + value + "}"
			}
			return anchor(value)
		}, ""), shared)
		_, isText := m.tree.(map[string]any)["name"].(string)
		if !isText || slices.ContainsFunc(schema.Check(m.tree), func(f structure.Failure) bool { return f.Pointer == "/name" }) {
			continue // the name has to be sound, since it is to be the anchor
		}
		for _, place := range slices.Sorted(maps.Keys(m.keys)) {
			path := tokens(place)
			tree := put(m.tree, []string{"name"}, func(any) any { return path[len(path)-1] })
			add("with an alias as "+place, written(tree, func(key, value string) string {
				if key == "name" {
					return "&k " + value
				}
				return value
			}, place), []int{m.keys[place]})
		}
	}
	return out
}

// MarkedFaults returns the texts that the reader refuses, with their markers: as they are,
// and in each of the places that inPlaces has, below which no key is said either.
func MarkedFaults(t *testing.T) []MarkedText {
	t.Helper()
	var out []MarkedText
	files := fixtures(t)
	for _, name := range names(files) {
		if len(faultsIn(string(files[name]))) == 0 || strings.HasPrefix(name, "bytes/") {
			continue
		}
		text, all, inKeys := markText(string(files[name]))
		want := faultsIn(text)
		out = append(out, MarkedText{Name: name, Text: text,
			never: slices.DeleteFunc(slices.Clone(all), func(n int) bool { return slices.Contains(inKeys, n) })})
		inside := inPlaces(name, text)
		for _, place := range slices.Sorted(maps.Keys(inside)) {
			if c := inside[place]; slices.Equal(faultsIn(c.text), want) {
				out = append(out, MarkedText{Name: name + ", " + place, Text: c.text, never: all, pointer: c.pointer, placed: true})
			}
		}
	}
	return out
}
