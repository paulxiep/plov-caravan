package structure

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// This file reads the schema's JSON for what a place takes: its keys, its values
// and its range. A place it cannot find gives no answer, never an error, since a
// diagnostic without that detail is better than none.

// tokensOf splits a JSON Pointer, or the fragment of a schema location, into its
// unescaped tokens.
func tokensOf(p string) []string {
	p = strings.TrimPrefix(p, "#")
	if p == "" {
		return nil
	}
	tokens := strings.Split(p, "/")[1:]
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return tokens
}

// valueAt returns the value at a place, or nil when there is none.
func valueAt(v any, place []string) any {
	for _, t := range place {
		switch x := v.(type) {
		case map[string]any:
			v = x[t]
		case []any:
			i, err := strconv.Atoi(t)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// node is a schema object.
type node map[string]any

// nodeAt returns the schema object at a place with what it refers to merged into
// it, so that its own members come first.
func (s *Schema) nodeAt(place []string) node {
	n, _ := valueAt(s.doc, place).(map[string]any)
	return s.merged(n)
}

func (s *Schema) merged(n node) node {
	out := maps.Clone(n)
	// A schema whose references form a ring compiles, so the steps are counted.
	for range 16 {
		ref, ok := n["$ref"].(string)
		if !ok {
			break
		}
		n, _ = valueAt(s.doc, tokensOf(ref)).(map[string]any)
		for k, v := range n {
			if _, stated := out[k]; !stated {
				out[k] = v
			}
		}
	}
	return out
}

// holder returns the place in the schema of the object that has the keyword at
// a location. The keyword of a condition stands in its branch, whose object is
// the one around it.
func holder(location string) []string {
	place := tokensOf(location)
	if len(place) == 0 {
		return nil
	}
	place = place[:len(place)-1]
	if n := len(place); n > 0 && (place[n-1] == "then" || place[n-1] == "else") {
		place = place[:n-1]
	}
	return place
}

// knownKeys returns the keys an object may have where a keyword at a location
// refused one, sorted. For a choice between several objects, and for one of
// them, those are the keys of all.
func (s *Schema) knownKeys(location string) []string {
	branches, ok := s.branches(location)
	if !ok {
		return s.nodeAt(holder(location)).keys()
	}
	var keys []string
	for _, b := range branches {
		keys = append(keys, b.keys()...)
	}
	return set(keys)
}

func (n node) keys() []string {
	p, _ := n["properties"].(map[string]any)
	return slices.Sorted(maps.Keys(p))
}

// nameForm returns the form of the keys of a map of names.
func (n node) nameForm() (form, bool) {
	p, _ := n["patternProperties"].(map[string]any)
	if len(p) != 1 || len(n.keys()) > 0 {
		return form{}, false
	}
	return formOf(slices.Collect(maps.Keys(p))[0])
}

func (n node) form() (form, bool) {
	p, _ := n["pattern"].(string)
	return formOf(p)
}

// values returns the listed values a place takes, or nil when it lists none.
func (n node) values() []string {
	if c, ok := n["const"]; ok {
		return []string{text(c)}
	}
	var out []string
	listed, _ := n["enum"].([]any)
	for _, v := range listed {
		out = append(out, text(v))
	}
	return out
}

// takes says in words what a place takes.
func (n node) takes() string {
	if v := n.values(); v != nil {
		return list(v, "or")
	}
	switch n["type"] {
	case "string":
		if f, ok := n.form(); ok {
			return f.what
		}
		return "text"
	case "boolean":
		return "true or false"
	case "integer":
		low, high := n["minimum"], n["maximum"]
		if low != nil && high != nil {
			return fmt.Sprintf("a whole number from %s to %s", plain(low), plain(high))
		}
		return "a whole number"
	case "array":
		return "a list"
	case "object":
		return "a map"
	}
	return "a value of another kind"
}

// mayBeEmpty says whether a place takes a map with nothing in it.
func (n node) mayBeEmpty() bool {
	return n["type"] == "object" && n["required"] == nil && n["minProperties"] == nil
}

// describes returns the first sentence of a place's description, to stand after
// a colon.
func (n node) describes() string {
	d, _ := n["description"].(string)
	d, _, _ = strings.Cut(d, ". ")
	d = strings.TrimSuffix(d, ".")
	if len(d) > 1 && (d[1] == ' ' || d[1] >= 'a' && d[1] <= 'z') {
		d = strings.ToLower(d[:1]) + d[1:]
	}
	return d
}

// says tells an author who lacks a key what to write there: the values or the
// range, where the place states one, and otherwise what the key is for.
func (n node) says() string {
	if d := n.describes(); d != "" && n.values() == nil && n["type"] != "integer" {
		return d
	}
	return n.takes()
}

// branches returns the objects of the choice a keyword at a location belongs to:
// the keyword of the choice itself, or one in a branch of it.
func (s *Schema) branches(location string) ([]node, bool) {
	place := holder(location)
	choice := s.nodeAt(place)["oneOf"]
	if n := len(place); n > 1 && place[n-2] == "oneOf" {
		choice = valueAt(s.doc, place[:n-1])
	}
	listed, ok := choice.([]any)
	if !ok {
		return nil, false
	}
	var out []node
	for _, b := range listed {
		if b, ok := b.(map[string]any); ok {
			if n := s.merged(b); n["type"] == "object" {
				out = append(out, n)
			}
		}
	}
	return out, true
}

// oneOfSeveral says whether an object may have only one of the keys knownKeys
// returns: it is a choice between objects of one required key each.
func (s *Schema) oneOfSeveral(location string) bool {
	branches, _ := s.branches(location)
	for _, b := range branches {
		if required, _ := b["required"].([]any); len(required) != 1 || len(b.keys()) != 1 {
			return false
		}
	}
	return len(branches) > 1
}

// member returns what the object of a keyword at a location says of a key.
func (s *Schema) member(location, key string) node {
	objects, ok := s.branches(location)
	if !ok {
		objects = []node{s.nodeAt(holder(location))}
	}
	for _, o := range objects {
		if n, ok := valueAt(map[string]any(o), []string{"properties", key}).(map[string]any); ok {
			return s.merged(n)
		}
	}
	return nil
}

// itemTakes says in words what each item of a list is.
func (s *Schema) itemTakes(n node) string {
	items, _ := n["items"].(map[string]any)
	ref, _ := items["$ref"].(string)
	if takes, ok := unions[ref+"/oneOf"]; ok {
		return takes
	}
	return s.merged(items).takes()
}

// options returns the values of a place that takes only a few, or nil.
func (n node) options() []any {
	if c, ok := n["const"]; ok {
		return []any{c}
	}
	if listed, ok := n["enum"].([]any); ok {
		return listed
	}
	if n["type"] == "boolean" {
		return []any{true, false}
	}
	return nil
}

// optionsAt returns the options of the object n that has the keyword at a
// location, or, where that keyword is a choice, those of its alternatives.
func (s *Schema) optionsAt(location string, n node) []any {
	choice, ok := valueAt(s.doc, tokensOf(location)).([]any)
	if !ok {
		return n.options()
	}
	var out []any
	for _, b := range choice {
		b, _ := b.(map[string]any)
		out = append(out, s.merged(b).options()...)
	}
	return out
}
