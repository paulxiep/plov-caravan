package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func parse(t *testing.T) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(Definition()))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		t.Fatal(err)
	}
	return root
}

// at follows a list of member names into a schema.
func at(t *testing.T, node map[string]any, names ...string) map[string]any {
	t.Helper()
	for _, n := range names {
		next, ok := node[n].(map[string]any)
		if !ok {
			t.Fatalf("the schema has no object %q in %q", n, names)
		}
		node = next
	}
	return node
}

func TestDefinitionIsACopy(t *testing.T) {
	Definition()[0] = 'x'
	if got := Definition()[0]; got != '{' {
		t.Errorf("a caller changed the embedded schema: it begins with %q", got)
	}
}

func TestDefinitionID(t *testing.T) {
	root := parse(t)
	if root["$id"] != DefinitionID {
		t.Errorf("$id is %v, DefinitionID is %s", root["$id"], DefinitionID)
	}
	if want := "https://json-schema.org/draft/2020-12/schema"; root["$schema"] != want {
		t.Errorf("$schema is %v, want %s", root["$schema"], want)
	}
}

// allowed holds every keyword the schema may use, with how its value holds
// further schemas. A keyword outside it needs a decision, since every reader
// of the schema has to know it.
var allowed = map[string]holds{
	"$schema": nothing, "$id": nothing, "$ref": nothing, "title": nothing, "description": nothing,
	"type": nothing, "required": nothing, "enum": nothing, "const": nothing, "pattern": nothing,
	"minimum": nothing, "maximum": nothing, "minProperties": nothing, "maxLength": nothing,
	"additionalProperties": one, "items": one, "if": one, "then": one,
	"$defs": named, "properties": named, "patternProperties": named,
	"oneOf": listed,
}

type holds int

const (
	nothing holds = iota
	one           // a schema
	named         // a map of schemas
	listed        // a list of schemas
)

// visit calls f for every schema that is an object, with its place.
func visit(node any, place string, f func(place string, s map[string]any)) {
	s, ok := node.(map[string]any)
	if !ok {
		return // true or false
	}
	f(place, s)
	for _, k := range slices.Sorted(maps.Keys(s)) {
		switch allowed[k] {
		case one:
			visit(s[k], place+"/"+k, f)
		case named:
			m, _ := s[k].(map[string]any)
			for _, n := range slices.Sorted(maps.Keys(m)) {
				visit(m[n], place+"/"+k+"/"+n, f)
			}
		case listed:
			l, _ := s[k].([]any)
			for i, x := range l {
				visit(x, fmt.Sprintf("%s/%s/%d", place, k, i), f)
			}
		}
	}
}

// unlisted returns the keywords the schema may not use where they stand: those
// outside allowed, and a $schema or a $id anywhere but at the root. Below the
// root a $id moves the base of the references beside it, and a $schema may
// change what the keywords mean.
func unlisted(root map[string]any) []string {
	var out []string
	visit(root, "#", func(place string, s map[string]any) {
		for _, k := range slices.Sorted(maps.Keys(s)) {
			_, ok := allowed[k]
			if !ok || place != "#" && (k == "$schema" || k == "$id") {
				out = append(out, place+"/"+k)
			}
		}
	})
	return out
}

func TestKeywords(t *testing.T) {
	if got := unlisted(parse(t)); got != nil {
		t.Errorf("keywords outside the list or out of place: %q", got)
	}
	control := parse(t)
	at(t, control, "$defs", "cronTrigger", "properties", "timezone")["format"] = "x"
	want := []string{"#/$defs/cronTrigger/properties/timezone/format"}
	if got := unlisted(control); !slices.Equal(got, want) {
		t.Errorf("with a keyword outside the list added, the check reports %q, want %q", got, want)
	}
	control = parse(t)
	at(t, control, "$defs", "id")["$id"] = "https://example.invalid/x.json"
	at(t, control, "$defs", "id")["$schema"] = "https://example.invalid/meta.json"
	want = []string{"#/$defs/id/$id", "#/$defs/id/$schema"}
	if got := unlisted(control); !slices.Equal(got, want) {
		t.Errorf("with $id and $schema below the root, the check reports %q, want %q", got, want)
	}
}

// outward returns the references that leave the schema. It reads every member
// of every object, whatever holds it, so that no part is taken for unused.
func outward(node any, place string) []string {
	var out []string
	switch n := node.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(n)) {
			if ref, ok := n[k].(string); ok && k == "$ref" && !strings.HasPrefix(ref, "#") {
				out = append(out, place+" "+ref)
			}
			out = append(out, outward(n[k], place+"/"+k)...)
		}
	case []any:
		for i, x := range n {
			out = append(out, outward(x, fmt.Sprintf("%s/%d", place, i))...)
		}
	}
	return out
}

func TestReferencesStayInside(t *testing.T) {
	if got := outward(parse(t), "#"); got != nil {
		t.Errorf("references that leave the schema: %q", got)
	}
	control := parse(t)
	at(t, control, "$defs")["unused"] = map[string]any{"$ref": "https://example.invalid/x.json"}
	want := []string{"#/$defs/unused https://example.invalid/x.json"}
	if got := outward(control, "#"); !slices.Equal(got, want) {
		t.Errorf("with a reference that leaves the schema added, the check reports %q, want %q", got, want)
	}
}

// open returns what is missing from the schemas that name members: each must
// state that it describes an object and that the object has no other member.
// The if and then beside a schema's own members are passed over, since they
// only repeat some of them.
func open(root map[string]any) []string {
	var out []string
	repeats := map[string]bool{}
	visit(root, "#", func(place string, s map[string]any) {
		_, fixed := s["properties"]
		_, free := s["patternProperties"]
		if fixed || free {
			repeats[place+"/if"], repeats[place+"/then"] = true, true
		}
		if s["type"] != "object" && !fixed && !free || repeats[place] {
			return
		}
		if s["type"] != "object" {
			out = append(out, place+" does not state the type object")
		}
		if s["additionalProperties"] != false {
			out = append(out, place+" admits members it does not name")
		}
	})
	return out
}

func TestEveryObjectIsClosed(t *testing.T) {
	if got := open(parse(t)); got != nil {
		t.Errorf("objects that are not closed: %q", got)
	}
	control := parse(t)
	trigger := at(t, control, "$defs", "httpTrigger")
	delete(trigger, "type")
	delete(trigger, "additionalProperties")
	want := []string{
		"#/$defs/httpTrigger does not state the type object",
		"#/$defs/httpTrigger admits members it does not name",
	}
	if got := open(control); !slices.Equal(got, want) {
		t.Errorf("with an object opened, the check reports %q, want %q", got, want)
	}
}

func TestEveryMemberIsDescribed(t *testing.T) {
	visit(parse(t), "#", func(place string, s map[string]any) {
		props, _ := s["properties"].(map[string]any)
		for name, p := range props {
			// Inside if and then a member only repeats one described beside them.
			if strings.HasSuffix(place, "/if") || strings.HasSuffix(place, "/then") {
				continue
			}
			if m, _ := p.(map[string]any); m["description"] == nil {
				t.Errorf("%s/properties/%s has no description", place, name)
			}
		}
	})
}

// members collects the paths of the members a schema accepts below prefix. A
// name the author chooses is written *, and [] stands for a list's items.
func members(t *testing.T, root, node map[string]any, prefix string, out map[string]bool) {
	t.Helper()
	add := func(name string, sub any) {
		p := name
		if prefix != "" {
			p = prefix + "." + name
		}
		out[p] = true
		if s, ok := sub.(map[string]any); ok {
			members(t, root, s, p, out)
		}
	}
	if ref, ok := node["$ref"].(string); ok {
		members(t, root, at(t, root, strings.Split(strings.TrimPrefix(ref, "#/"), "/")...), prefix, out)
	}
	props, _ := node["properties"].(map[string]any)
	for name, sub := range props {
		add(name, sub)
	}
	named, _ := node["patternProperties"].(map[string]any)
	for _, sub := range named {
		add("*", sub)
	}
	if items, ok := node["items"].(map[string]any); ok {
		members(t, root, items, prefix+"[]", out)
	}
	branches, _ := node["oneOf"].([]any)
	for _, b := range branches {
		members(t, root, b.(map[string]any), prefix, out)
	}
	// if and then admit no member: the object is closed by what stands beside
	// them.
}

// TestMembers compares the schema with a list written from the format's
// description and not from the schema.
func TestMembers(t *testing.T) {
	raw, err := os.ReadFile("testdata/definition-keys.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Fields(string(raw))
	if !slices.IsSorted(want) || len(slices.Compact(slices.Clone(want))) != len(want) {
		t.Error("definition-keys.txt is not sorted by bytes, or repeats a line")
	}
	root := parse(t)
	found := map[string]bool{}
	members(t, root, root, "", found)
	got := slices.Sorted(maps.Keys(found))
	for _, p := range got {
		if !slices.Contains(want, p) {
			t.Errorf("the schema accepts %s, which definition-keys.txt does not list", p)
		}
	}
	for _, p := range want {
		if !found[p] {
			t.Errorf("definition-keys.txt lists %s, which the schema does not accept", p)
		}
	}
	t.Logf("%d members in the schema, %d in definition-keys.txt", len(got), len(want))
}

// differs reports the first construct of a pattern that Go's regexp (RE2) and
// ECMA-262 do not both have with one meaning, or "". The constructs are:
//
//   - a group that begins with "(?": flags, names and lookaround;
//   - a backslash before anything but a syntax character: \s, \b, \A, \z, \Q,
//     \p, \x, a backreference and the like, which one of the two lacks or reads
//     differently, and \d and \w, which other validators read as Unicode;
//   - "." outside a class, which ECMA-262 does not let match every line
//     terminator that RE2 does;
//   - "[]" and "[^]", a class of nothing and of everything in ECMA-262, and the
//     beginning of a class that holds "]" in RE2;
//   - "[:" inside a class, which begins a named class in RE2 only.
//
// Neither "^" nor "$" is among them: without a flag both languages match them
// at the ends of the text only.
func differs(pattern string) string {
	inClass := false
	for i := 0; i < len(pattern); i++ {
		rest := pattern[i:]
		switch {
		case rest[0] == '\\':
			if len(rest) < 2 || !strings.ContainsRune(`^$\.*+?()[]{}|/`, rune(rest[1])) {
				return rest[:min(2, len(rest))]
			}
			i++
		case inClass && strings.HasPrefix(rest, "[:"):
			return "[:"
		case inClass:
			inClass = rest[0] != ']'
		case strings.HasPrefix(rest, "(?"):
			return "(?"
		case strings.HasPrefix(rest, "[]"):
			return "[]"
		case strings.HasPrefix(rest, "[^]"):
			return "[^]"
		case rest[0] == '[':
			inClass = true
		case rest[0] == '.':
			return "."
		}
	}
	return ""
}

func TestPatterns(t *testing.T) {
	checked := map[string]bool{}
	check := func(place, pattern string) {
		checked[pattern] = true
		if _, err := regexp.Compile(pattern); err != nil {
			t.Errorf("%s: %v", place, err)
		}
		if c := differs(pattern); c != "" {
			t.Errorf("%s: %q uses %q, which has no one meaning in RE2 and ECMA-262", place, pattern, c)
		}
	}
	visit(parse(t), "#", func(place string, s map[string]any) {
		if p, ok := s["pattern"].(string); ok {
			check(place+"/pattern", p)
		}
		m, _ := s["patternProperties"].(map[string]any)
		for p := range m {
			check(place+"/patternProperties", p)
		}
	})
	t.Logf("%d different patterns", len(checked))
	if len(checked) == 0 {
		t.Error("the schema has no pattern to check")
	}

	for pattern, want := range map[string]string{
		`^(?!a)b$`: "(?", `^(?i)b$`: "(?", `\d+`: `\d`, `[\s]`: `\s`, `(a)\1`: `\1`, `a\z`: `\z`, `a\`: `\`,
		`a.b`: ".", `[]a]`: "[]", `[^]a]`: "[^]", `[[:alpha:]]`: "[:",
		`^a\.b[.(?]\\$`: "",
	} {
		if got := differs(pattern); got != want {
			t.Errorf("%q: the check reports %q, want %q", pattern, got, want)
		}
	}
}

func unbounded(root map[string]any) []string {
	var out []string
	visit(root, "#", func(place string, s map[string]any) {
		if s["type"] != "integer" {
			return
		}
		for _, k := range []string{"minimum", "maximum"} {
			n, ok := s[k].(json.Number)
			if !ok {
				out = append(out, place+"/"+k)
			} else if _, err := n.Int64(); err != nil {
				out = append(out, place+"/"+k+": "+err.Error())
			}
		}
	})
	return out
}

func TestIntegersAreBounded(t *testing.T) {
	if got := unbounded(parse(t)); got != nil {
		t.Errorf("integers without a bound: %q", got)
	}
	control := parse(t)
	delete(at(t, control, "$defs", "httpTrigger", "properties", "port"), "maximum")
	want := []string{"#/$defs/httpTrigger/properties/port/maximum"}
	if got := unbounded(control); !slices.Equal(got, want) {
		t.Errorf("with a bound removed, the check reports %q, want %q", got, want)
	}
}
