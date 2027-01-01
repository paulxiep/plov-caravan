package load

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// The tests here put a marker into each text of a file that may not be shown, and look
// for the markers in all that is said of the file. A marker is a word that is found
// again in any letter case and with any separators put into it.

// markerOf returns the letters and the digits of marker n. Neither is a part of a word
// that Caravan says, or of the marker of another number.
func markerOf(n int) (letters, digits string) {
	return "zq" + string([]rune{rune('a' + n/676%26), rune('a' + n/26%26), rune('a' + n%26)}) + "k", fmt.Sprint(907_000_000 + n)
}

// candidates returns texts with marker n in place of a text. Many keep the text as well,
// since what is wrong with it is to stay wrong in the same way.
func candidates(s string, n int) []string {
	small, digits := markerOf(n)
	large := strings.ToUpper(small)
	return []string{s + small, small + s, s + large, large + s, s + digits, digits + s, s + " " + small, small, large, digits,
		s + "-" + small, "/" + small, digits + "s", digits + ".5"}
}

func numberCandidates(s string, n int) []string {
	_, digits := markerOf(n)
	return []string{s + digits, "-" + digits, "0." + digits, digits, s + "." + digits, "1." + digits}
}

var separators = regexp.MustCompile(`[^\pL\pN]+`)

func squeezed(s string) string { return strings.ToLower(separators.ReplaceAllString(s, "")) }

// leaked returns those of the markers that a finding has in it.
func leaked(d diag.Diagnostic, markers []int) []string {
	var out []string
	said := squeezed(d.Message) + "\n" + squeezed(d.Hint) + "\n" + squeezed(d.Pointer)
	for _, n := range markers {
		letters, digits := markerOf(n)
		for _, m := range []string{letters, digits} {
			if strings.Contains(said, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// nothingLeaks reads a text in both ways, and requires that no finding has any of the
// markers. It returns the findings of loading.
func nothingLeaks(t *testing.T, name, text string, markers []int) diag.Diagnostics {
	t.Helper()
	_, read := Read("f", []byte(text))
	_, loaded := Definition("f", []byte(text))
	for _, d := range slices.Concat(read, loaded) {
		if found := leaked(d, markers); len(found) > 0 {
			t.Errorf("%s: %q is shown in\n%+v\nof\n%s", name, found, d, text)
		}
	}
	return loaded
}

// tokens returns the tokens of a pointer, unescaped.
func tokens(pointer string) []string {
	var out []string
	for i, token := range strings.Split(pointer, "/") {
		if i > 0 {
			out = append(out, strings.NewReplacer("~1", "/", "~0", "~").Replace(token))
		}
	}
	return out
}

// marking is a definition that is being given its markers.
type marking struct {
	t      *testing.T
	schema *structure.Schema
	tree   any
	next   int
	// keys and values have the number of the marker at each place, by its pointer.
	keys, values map[string]int
	branches     []string // of the definition before
	codes        []string
}

// branches returns the rules of the schema that refuse a value, sorted.
func branches(schema *structure.Schema, tree any) []string {
	var out []string
	for _, f := range schema.Check(tree) {
		out = append(out, f.Keyword+" at "+f.Location)
	}
	slices.Sort(out)
	return out
}

func codesOf(schema *structure.Schema, tree any) []string {
	report := schema.Diagnose(tree, structure.Given{View: display.Built()})
	var out []string
	for i := range report.Len() {
		out = append(out, report.Finding(i).Code)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func within(some, all []string) bool {
	return !slices.ContainsFunc(some, func(s string) bool { return !slices.Contains(all, s) })
}

// same says whether a tree is refused by the rules that refuse the one before.
func (m *marking) same(tree any) bool {
	return slices.Equal(branches(m.schema, tree), m.branches) && within(m.codes, codesOf(m.schema, tree))
}

// put returns a copy of a tree in which edit has changed what is at a place.
func put(tree any, place []string, edit func(any) any) any {
	if len(place) == 0 {
		return edit(tree)
	}
	switch v := tree.(type) {
	case map[string]any:
		v = maps.Clone(v)
		v[place[0]] = put(v[place[0]], place[1:], edit)
		return v
	case []any:
		v = slices.Clone(v)
		for i := range v {
			if fmt.Sprint(i) == place[0] {
				v[i] = put(v[i], place[1:], edit)
			}
		}
		return v
	}
	return tree
}

// mark gives each text of a tree a marker, where the same rules then still refuse the
// tree. Keys of the format are left, and the version, which has to be what it is.
func (m *marking) mark(place []string) {
	v := at(m.tree, place)
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			inside := append(slices.Clone(place), key)
			if !display.Changed().Key(pointer(inside)).Shown() {
				for _, instead := range candidates(key, m.next) {
					tree := put(m.tree, place, func(v any) any {
						object := maps.Clone(v.(map[string]any))
						object[instead] = object[key]
						delete(object, key)
						return object
					})
					if m.same(tree) {
						m.tree, inside[len(place)] = tree, instead
						m.keys[pointer(inside)] = m.next
						break
					}
				}
				m.next++
			}
			m.mark(inside)
		}
	case []any:
		for i := range v {
			m.mark(append(slices.Clone(place), fmt.Sprint(i)))
		}
	case string:
		m.scalar(place, candidates(v, m.next), func(s string) any { return s })
	case json.Number:
		m.scalar(place, numberCandidates(v.String(), m.next), func(s string) any { return json.Number(s) })
	}
}

func (m *marking) scalar(place, instead []string, value func(string) any) {
	if pointer(place) == "/caravan" {
		return
	}
	for _, s := range instead {
		if tree := put(m.tree, place, func(any) any { return value(s) }); m.same(tree) {
			m.tree = tree
			m.values[pointer(place)] = m.next
			break
		}
	}
	m.next++
}

func at(tree any, place []string) any {
	for _, token := range place {
		switch v := tree.(type) {
		case map[string]any:
			tree = v[token]
		case []any:
			for i := range v {
				if fmt.Sprint(i) == token {
					tree = v[i]
					break
				}
			}
		}
	}
	return tree
}

// written writes a tree as YAML, with each member of the root on lines of its own.
// Each is written by hand where that gives a text for it, and otherwise in the form
// of JSON. A key that aliased names is written as the alias *k.
func written(tree any, byHand func(key, value string) string, aliased string) string {
	var write func(v any, at string) string
	write = func(v any, at string) string {
		switch v := v.(type) {
		case map[string]any:
			var members []string
			for _, key := range slices.Sorted(maps.Keys(v)) {
				inside := at + "/" + escape.Replace(key)
				name := inJSON(key)
				if inside == aliased {
					name = "*k "
				}
				members = append(members, name+": "+write(v[key], inside))
			}
			return "{" + strings.Join(members, ", ") + "}"
		case raw:
			return string(v)
		case []any:
			var items []string
			for i, item := range v {
				items = append(items, write(item, at+"/"+fmt.Sprint(i)))
			}
			return "[" + strings.Join(items, ", ") + "]"
		}
		return inJSON(v)
	}
	var b strings.Builder
	object := tree.(map[string]any)
	// The version and the name are first, so that an anchor stands before its alias.
	order := slices.SortedFunc(maps.Keys(object), func(a, b string) int {
		first := func(s string) int { return slices.Index([]string{"name", "caravan"}, s) }
		if c := first(b) - first(a); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, key := range order {
		at := "/" + escape.Replace(key)
		name, value := inJSON(key), write(object[key], at)
		if at == aliased {
			name = "*k "
		}
		if byHand != nil {
			value = byHand(key, value)
		}
		b.WriteString(name + ": " + value + "\n")
	}
	return b.String()
}

func inJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// refusedDefinitions returns the value of each definition that the schema refuses.
func refusedDefinitions(t *testing.T) map[string]any {
	out := map[string]any{}
	for _, files := range []map[string][]byte{corpus(t, "schema/reject"), fixtures(t)} {
		for name, data := range files {
			read, _ := Read("", data)
			_, found := Definition("", data)
			if read.Version == VersionCurrent && read.Tree != nil && len(found) > 0 {
				out[name] = read.Tree
			}
		}
	}
	return out
}

// TestWhatIsShown marks every definition that the schema refuses. Each is then written
// in ways that make its text shared: as it is, for what stands at closed places; with
// an anchor on every member of the root; with a merge key around every map there; and
// with each written key as an alias. None of the markers is said.
func TestWhatIsShown(t *testing.T) {
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	refused := refusedDefinitions(t)
	files := slices.Sorted(maps.Keys(refused))
	cases, marked, seen, plainly := 0, 0, map[string]bool{}, 0
	for _, name := range files {
		m := &marking{t: t, schema: schema, tree: refused[name], keys: map[string]int{}, values: map[string]int{}}
		m.branches, m.codes = branches(schema, m.tree), codesOf(schema, m.tree)
		m.mark(nil)
		marked += len(m.keys) + len(m.values)
		for _, f := range schema.Check(m.tree) {
			unmarked(t, name, m, f)
		}

		holds := func(form, text string, markers []int, wanted []string) {
			t.Helper()
			cases++
			read, found := Read("", []byte(text))
			if len(found) > 0 {
				t.Fatalf("%s, %s: %+v\n%s", name, form, found, text)
			}
			if got := branches(schema, read.Tree); !within(wanted, got) {
				t.Errorf("%s, %s: made for %q, and refused by %q", name, form, wanted, got)
			}
			for _, b := range wanted {
				seen[b] = true
			}
			if found := nothingLeaks(t, name+", "+form, text, markers); len(found) == 0 {
				t.Errorf("%s, %s: no finding", name, form)
			}
		}

		var closed, shared []int
		for place, n := range m.keys {
			// The key of a member of the root is written beside the anchor, and is its own.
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
		if len(closed) > 0 {
			holds("as it is", written(m.tree, nil, ""), closed, m.branches)
		}
		i := 0
		anchored := written(m.tree, func(key, value string) string {
			if key == "caravan" {
				return value
			}
			i++
			return fmt.Sprintf("&s%d %s", i, value)
		}, "")
		holds("anchored", anchored, shared, m.branches)
		merged := written(m.tree, func(key, value string) string {
			switch {
			case key == "caravan":
				return value
			case value[0] == '{' && value != "{}":
				return "{<<: " + value + "}"
			}
			return "&" + squeezed(key) + " " + value
		}, "")
		holds("merged", merged, shared, m.branches)

		// The same value after a change in Go shows none of its text, and no written key.
		everything := slices.Concat(slices.Collect(maps.Values(m.keys)), slices.Collect(maps.Values(m.values)))
		changed := schema.Diagnose(m.tree, structure.Given{View: display.Changed()})
		for i := range changed.Len() {
			f := changed.Advise(i)
			if found := leaked(f.Diagnostic, everything); len(found) > 0 {
				t.Errorf("%s, changed: %q is shown in %+v", name, found, f)
			}
			if display.Changed().Pointer(f.Pointer) != f.Pointer {
				t.Errorf("%s, changed: a written key is in %q", name, f.Pointer)
			}
		}
		// A control: without what the text says of its parts, the markers are said.
		report := schema.Diagnose(m.tree, structure.Given{View: display.Built()})
		for i := range report.Len() {
			if len(leaked(report.Advise(i).Diagnostic, shared)) > 0 {
				plainly++
				break
			}
		}

		if slices.ContainsFunc(schema.Check(m.tree), func(f structure.Failure) bool { return f.Pointer == "/name" }) {
			continue // the name of the definition is to be the anchor
		}
		if name, ok := m.tree.(map[string]any)["name"]; !ok || reflect.TypeOf(name) != reflect.TypeOf("") {
			continue
		}
		for place, n := range m.keys {
			path := tokens(place)
			tree := put(m.tree, []string{"name"}, func(any) any { return path[len(path)-1] })
			text := written(tree, func(key, value string) string {
				if key == "name" {
					return "&k " + value
				}
				return value
			}, place)
			holds("with an alias as "+place, text, []int{n}, slices.DeleteFunc(slices.Clone(m.branches), func(b string) bool {
				return strings.Contains(b, "at #/properties/name")
			}))
		}
	}
	t.Logf("%d definitions with %d markers in %d cases for %d rules; %d show a marker where all of the text is their own", len(files), marked, cases, len(seen), plainly)
	if len(files) < 180 || marked < 1000 || cases < 700 || len(seen) < 60 || plainly < 80 {
		t.Error("too few for a test")
	}
}

// raw is a text that written puts into a file as it is.
type raw string

// lists returns the places of the lists in a tree.
func lists(tree any, place []string) [][]string {
	var out [][]string
	switch v := tree.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(out, lists(v[key], append(slices.Clone(place), key))...)
		}
	case []any:
		out = append(out, place)
		for i, item := range v {
			out = append(out, lists(item, append(slices.Clone(place), fmt.Sprint(i)))...)
		}
	}
	return out
}

// TestDigitKeysInLists puts a map in place of each list of every definition that the
// schema refuses. Its key looks like the number of an item and is a marker, and its value
// is one the reader refuses, so that the finding is below the key. The map is shared in
// each of the ways there are, and the key is then not said.
func TestDigitKeysInLists(t *testing.T) {
	refused := refusedDefinitions(t)
	cases, places := 0, map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(refused)) {
		for n, place := range lists(refused[name], nil) {
			_, digits := markerOf(n)
			_, other := markerOf(n + 1000)
			for form, c := range map[string]struct {
				text   string
				faults int // below the place
			}{
				"in quotes, anchored":     {"&d0 {\"" + digits + "\": 010}", 1},
				"without, anchored":       {"&d0 {" + digits + ": 010}", 2},
				"in a merge key":          {"{<<: {\"" + digits + "\": 010}}", 1},
				"as an anchored key":      {"{&d0 \"" + digits + "\" : 010}", 1},
				"further below":           {"&d0 {\"" + digits + "\": {\"" + other + "\": [010]}}", 1},
				"below a key of a letter": {"{&d0 \"" + digits + "\" : {b: 010}}", 1},
			} {
				tree := put(refused[name], place, func(any) any { return raw(c.text) })
				text := written(tree, nil, "")
				below := 0
				_, all := exactFindings(t, []byte(text))
				for _, f := range all {
					if strings.HasPrefix(f.exact, pointer(place)+"/"+digits) {
						if below++; f.Pointer != pointer(place) {
							t.Errorf("%s, %s at %q: the pointer is %q", name, form, pointer(place), f.Pointer)
						}
					}
				}
				if below != c.faults {
					t.Errorf("%s, %s at %q: %d findings below the key, want %d", name, form, pointer(place), below, c.faults)
				}
				nothingLeaks(t, name+", "+form, text, []int{n, n + 1000})
				cases++
			}
			places[place[0]+" "+place[len(place)-1]] = true
		}
	}
	t.Logf("%d cases for lists at %q", cases, slices.Sorted(maps.Keys(places)))
	if cases < 100 || len(places) < 4 {
		t.Error("too few for a test")
	}
}

// unmarked requires that the text a rule refuses has a marker, unless no other text
// would be refused as it is.
func unmarked(t *testing.T, name string, m *marking, f structure.Failure) {
	t.Helper()
	if f.Keyword == "additionalProperties" || f.Keyword == "propertyNames" {
		return // the key is looked for by its place, in the forms with an alias
	}
	if _, ok := m.values[f.Pointer]; ok {
		return
	}
	switch v := at(m.tree, tokens(f.Pointer)).(type) {
	case string:
		reserved := []string{diag.DefinitionReserved.String(), diag.DefinitionDeclined.String()}
		if v != "" && !slices.ContainsFunc(reserved, func(c string) bool { return slices.Contains(m.codes, c) }) {
			t.Errorf("%s: %q at %s has no marker, for %s at %s", name, v, f.Pointer, f.Keyword, f.Location)
		}
	case json.Number:
		t.Errorf("%s: %s at %s has no marker, for %s at %s", name, v, f.Pointer, f.Keyword, f.Location)
	}
}
