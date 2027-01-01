package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The keys of the format, walked from the schema. A keyword of the schema that the walk does
// not read is an error, so that nothing the schema says is left out without a word.

type node = map[string]any

// keywords are those that the walk reads, or that say nothing a table of keys would hold.
var keywords = map[string]bool{
	"$schema": true, "$id": true, "$defs": true, "$ref": true, "title": true, "description": true,
	"type": true, "const": true, "enum": true, "pattern": true, "maxLength": true,
	"minimum": true, "maximum": true, "items": true, "oneOf": true, "properties": true,
	"patternProperties": true, "additionalProperties": true, "required": true,
	"minProperties": true, "if": true, "then": true,
}

// keyRow is one key path with what is told of it.
type keyRow struct {
	path, required, value, meaning string
}

type walker struct {
	defs  node
	used  map[string]bool // the definitions that were reached
	kinds map[string]bool // the definitions that a value is named after
	rows  []keyRow
}

// walkSchema returns a row for each key path of a schema, and the named kinds of value.
func walkSchema(data []byte) (rows []keyRow, kinds []keyRow, err error) {
	var root node
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, nil, fmt.Errorf("the schema: %w", err)
	}
	defs, _ := root["$defs"].(node)
	w := &walker{defs: defs, used: map[string]bool{}, kinds: map[string]bool{}}
	if err := w.members("", root, "yes"); err != nil {
		return nil, nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		if !w.used[name] {
			return nil, nil, fmt.Errorf("the schema: no key leads to the definition %q", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(w.kinds)) {
		def, _ := defs[name].(node)
		description, _ := def["description"].(string)
		pattern, _ := def["pattern"].(string)
		kinds = append(kinds, keyRow{path: name, value: code(pattern), meaning: text(description)})
	}
	return w.rows, kinds, nil
}

// resolve returns a node with what it refers to: what is written beside a "$ref" holds over
// the definition. kind is the name of the definition, if a value can be named after it.
func (w *walker) resolve(n node, where string) (out node, kind string, err error) {
	for k := range n {
		if !keywords[k] {
			return nil, "", fmt.Errorf("the schema: %s has the keyword %q, which refgen does not render", place(where), k)
		}
	}
	ref, ok := n["$ref"].(string)
	if !ok {
		return n, "", nil
	}
	name, ok := strings.CutPrefix(ref, "#/$defs/")
	def, found := w.defs[name].(node)
	if !ok || !found {
		return nil, "", fmt.Errorf("the schema: %s refers to %q, which is not there", place(where), ref)
	}
	w.used[name] = true
	out, kind, err = w.resolve(def, "$defs."+name)
	if err != nil {
		return nil, "", err
	}
	out = maps.Clone(out)
	for k, v := range n {
		if k != "$ref" {
			out[k] = v
		}
	}
	if _, isPattern := out["pattern"]; isPattern && out["type"] == "string" && kind == "" {
		kind = name
	}
	return out, kind, nil
}

func place(where string) string {
	if where == "" {
		return "the top level"
	}
	return where
}

// members adds the rows of the keys of an object, whose path is given. yes is what is said of
// a key that is required.
func (w *walker) members(path string, n node, yes string) error {
	n, _, err := w.resolve(n, path)
	if err != nil {
		return err
	}
	required := map[string]string{}
	for _, name := range stringsOf(n["required"]) {
		required[name] = yes
	}
	if err := conditional(n, required); err != nil {
		return fmt.Errorf("the schema: %s: %w", place(path), err)
	}
	properties, _ := n["properties"].(node)
	names := slices.Sorted(maps.Keys(properties))
	// The keys that are always required come first.
	slices.SortStableFunc(names, func(a, b string) int {
		switch {
		case (required[a] == yes) == (required[b] == yes):
			return 0
		case required[a] == yes:
			return -1
		}
		return 1
	})
	for _, name := range names {
		child, ok := properties[name].(node)
		if !ok {
			return fmt.Errorf("the schema: %s.%s is not a schema", place(path), name)
		}
		needed := required[name]
		if needed == "" {
			needed = "no"
		}
		if err := w.key(join(path, name), child, needed); err != nil {
			return err
		}
	}
	patterns, _ := n["patternProperties"].(node)
	if len(patterns) > 1 {
		return fmt.Errorf("the schema: %s has several patterns of names", place(path))
	}
	for _, pattern := range slices.Sorted(maps.Keys(patterns)) {
		child, ok := patterns[pattern].(node)
		if !ok {
			return fmt.Errorf("the schema: %s.* is not a schema", place(path))
		}
		if err := w.key(join(path, "*"), child, "—"); err != nil {
			return err
		}
	}
	return nil
}

// conditional reads the one form of "if" that the schema has: a key that is required where
// another one has a value.
func conditional(n node, required map[string]string) error {
	when, hasIf := n["if"].(node)
	then, hasThen := n["then"].(node)
	if !hasIf && !hasThen {
		return nil
	}
	properties, _ := when["properties"].(node)
	keys := stringsOf(when["required"])
	var value string
	if len(keys) == 1 && len(properties) == 1 {
		if one, _ := properties[keys[0]].(node); len(one) == 1 {
			value, _ = one["const"].(string)
		}
	}
	needed := stringsOf(then["required"])
	// What "then" says of a key beyond that it is there would be told nowhere.
	members, _ := then["properties"].(node)
	plain := len(members) == len(needed)
	for _, name := range needed {
		plain = plain && members[name] == true
	}
	if value == "" || len(needed) == 0 || len(when) != 2 || len(then) != 2 || !plain {
		return fmt.Errorf(`a form of "if" and "then" that refgen does not render`)
	}
	for _, name := range needed {
		required[name] = "when " + code(keys[0]) + " is " + code(value)
	}
	return nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func stringsOf(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, one := range list {
		if s, ok := one.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// key adds the row of one key and then those below it.
func (w *walker) key(path string, n node, required string) error {
	resolved, _, err := w.resolve(n, path)
	if err != nil {
		return err
	}
	value, err := w.value(path, n)
	if err != nil {
		return err
	}
	description, _ := resolved["description"].(string)
	if description == "" {
		return fmt.Errorf("the schema: %s has no description", path)
	}
	w.rows = append(w.rows, keyRow{path, required, value, text(description)})
	return w.below(path, resolved)
}

// below adds the rows of what a value can hold.
func (w *walker) below(path string, n node) error {
	if alternatives, ok := n["oneOf"].([]any); ok {
		for _, a := range alternatives {
			one, _ := a.(node)
			resolved, _, err := w.resolve(one, path)
			if err != nil {
				return err
			}
			if resolved["type"] == "object" {
				yes := "yes"
				if len(stringsOf(resolved["required"])) > 1 {
					yes = "yes, in the object form"
				} else if len(stringsOf(resolved["required"])) == 1 {
					yes = "one of " + strconv.Itoa(len(alternatives)) + " forms"
				}
				if err := w.members(path, resolved, yes); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if items, ok := n["items"].(node); ok {
		resolved, _, err := w.resolve(items, path+"[]")
		if err != nil {
			return err
		}
		return w.below(path+"[]", resolved)
	}
	return w.members(path, n, "yes")
}

// value says in words what a key takes.
func (w *walker) value(path string, n node) (string, error) {
	n, kind, err := w.resolve(n, path)
	if err != nil {
		return "", err
	}
	if alternatives, ok := n["oneOf"].([]any); ok {
		var said []string
		for _, a := range alternatives {
			one, _ := a.(node)
			v, err := w.value(path, one)
			if err != nil {
				return "", err
			}
			said = append(said, v)
		}
		return strings.Join(slices.Compact(said), "; or "), nil
	}
	if v, ok := n["const"].(string); ok {
		return code(strconv.Quote(v)) + ", a string", nil
	}
	if values := stringsOf(n["enum"]); len(values) > 0 {
		for i := range values {
			values[i] = code(values[i])
		}
		return "one of " + strings.Join(values, ", "), nil
	}
	switch n["type"] {
	case "boolean":
		return code("true") + " or " + code("false"), nil
	case "integer":
		low, high := n["minimum"], n["maximum"]
		if low == nil || high == nil {
			return "", fmt.Errorf("the schema: %s is a number without both bounds", path)
		}
		return fmt.Sprintf("whole number from %s to %s", number(low), number(high)), nil
	case "string":
		out := "string"
		if kind != "" {
			w.kinds[kind] = true
			out = "[" + kind + "](#kinds-of-value)"
		} else if pattern, ok := n["pattern"].(string); ok {
			out += " matching " + code(pattern)
		}
		if most, ok := n["maxLength"]; ok {
			out += ", at most " + number(most) + " characters"
		}
		return out, nil
	case "array":
		items, _ := n["items"].(node)
		v, err := w.value(path+"[]", items)
		return "list; each item: " + v, err
	case "object":
		patterns, _ := n["patternProperties"].(node)
		properties, _ := n["properties"].(node)
		if len(patterns) == 1 {
			out := "map; names match " + code(slices.Collect(maps.Keys(patterns))[0])
			if least, ok := n["minProperties"]; ok {
				out += "; at least " + number(least)
			}
			return out, nil
		}
		var names []string
		for _, name := range slices.Sorted(maps.Keys(properties)) {
			names = append(names, code(name))
		}
		out := "object with " + strings.Join(names, ", ")
		if least, ok := n["minProperties"]; ok {
			out += " (at least " + number(least) + ")"
		}
		return out, nil
	}
	return "", fmt.Errorf("the schema: %s has a value that refgen does not render", path)
}

func number(v any) string {
	f, _ := v.(float64)
	return strconv.FormatFloat(f, 'f', -1, 64)
}
