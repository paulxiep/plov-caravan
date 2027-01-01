package load

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
)

// longName returns a definition with one wagon of a long name and a list of
// callers, as JSON or as YAML. The schema sets no limit to the length of that name.
func longName(form string, length int, callers []string) []byte {
	name := "B" + strings.Repeat("b", length-1)
	list := strings.Join(callers, ", ")
	if form == "JSON" {
		return fmt.Appendf(nil, `{"caravan": "0.1", "name": "shop", "entries": {"api": {}}, "targets": {"local": {"runtime": "docker-compose"}}, "seams": {%q: {"callers": [%s]}}}`, name, list)
	}
	return fmt.Appendf(nil, "caravan: \"0.1\"\nname: shop\nentries: { api: {} }\ntargets: { local: { runtime: docker-compose } }\nseams:\n  ? %s\n  : callers: [%s]\n", name, list)
}

// TestLongNames: what the pointers of a text come to has a limit. A definition
// just under it is read and judged, and one with a single caller more has one
// finding, whether the schema would accept it or not.
//
// Each reader counts for itself, so both forms are read on both sides of the
// limit. What the schema refuses is the same for both, and is looked at in one.
func TestLongNames(t *testing.T) {
	const length = 100_000
	under := maxPointers/length - 2 // the wagon and its list have the name in their pointers too
	valid := slices.Repeat([]string{`"api"`}, under)
	invalid := slices.Clone(valid)
	invalid[under-1] = "7"

	for _, form := range []string{"JSON", "YAML"} {
		if l, found := Definition("", longName(form, length, valid)); l.Definition == nil || len(found) > 0 {
			t.Errorf("%s under the limit: %d findings", form, len(found))
		}
	}
	_, found := Definition("", longName("YAML", length, invalid))
	if len(found) != 1 || found[0].Code != diag.DefinitionWrongType.String() || !strings.HasSuffix(found[0].Pointer, fmt.Sprintf("/callers/%d", under-1)) {
		t.Errorf("a wrong caller under the limit: %d findings", len(found))
	}
	for _, form := range []string{"JSON", "YAML"} {
		for _, callers := range [][]string{valid, invalid} {
			_, found := Definition("", longName(form, length, append(slices.Clone(callers), `"api"`)))
			if len(found) != 1 || found[0].Code != diag.DefinitionTooLarge.String() || !strings.HasPrefix(found[0].Message, "the keys of the file") || !strings.HasSuffix(found[0].Pointer, fmt.Sprintf("/callers/%d", under)) {
				t.Errorf("%s over the limit: %d findings", form, len(found))
			}
		}
	}
	// A key that is merged and always overridden never becomes a value.
	merges := maxPointers/length + 1
	text := "a: &a\n  ? " + strings.Repeat("k", length) + "\n  : 1\nb:\n  <<: [" + strings.Repeat("*a, ", merges) + "]\n"
	if _, found := Read("", []byte(text)); len(found) != 1 || found[0].Code != diag.DefinitionTooLarge.String() {
		t.Errorf("a long key merged many times: %d findings", len(found))
	}
}

// TestPointerLengths: the length the reader keeps is that of the pointer.
func TestPointerLengths(t *testing.T) {
	r := &reading{}
	for _, token := range []string{"a/b", "~", "", "é~/", "12"} {
		r.push(token)
		if got := len(pointer(r.path)); got != r.length {
			t.Errorf("%q: %d, want %d", r.path, r.length, got)
		}
	}
	for range 7 {
		r.pop()
	}
	if r.length != 0 {
		t.Errorf("%d bytes left", r.length)
	}
}

// repeated returns a definition in which entries hold one long string between
// them, used through an alias of the string or of its map, or brought in by a merge
// key. Written out as JSON it has size bytes. It ends with the last use, and uses
// says how many there are.
//
// The string is the path of a cron trigger, of which the schema looks at the first
// character only. Judging eight megabytes of another string takes seconds.
func repeated(t *testing.T, how string, version bool, size int) (text []byte, uses int) {
	t.Helper()
	const long = 64 << 10
	uses = maxWritten/long - 1
	head := ""
	if version {
		head = "caravan: \"0.1\"\n"
	}
	build := func(padding int) []byte {
		var b strings.Builder
		b.WriteString(head + "name: shop\ntargets: { local: { runtime: docker-compose } }\ncompose: " + strings.Repeat("c", padding) + "\nentries:\n")
		const entry = "{ triggers: [{ cron: { schedule: daily, path: %s } }] }"
		first, next := fmt.Sprintf(entry, "&long %s"), fmt.Sprintf(entry, "*long")
		switch how {
		case "map":
			first, next = "&long "+entry, "*long"
		case "merge":
			first, next = "&long "+entry, "{ <<: *long }"
		}
		fmt.Fprintf(&b, "  e0: "+first+"\n", "/"+strings.Repeat("p", long-1))
		for i := range uses - 1 {
			fmt.Fprintf(&b, "  e%d: %s\n", i+1, next)
		}
		return []byte(b.String())
	}
	res, found := Read("", build(1))
	if len(found) > 0 {
		t.Fatal(found)
	}
	return build(1 + size - sizeOf(res.Tree).written), uses
}

// TestLongTexts: what a value comes to as JSON has a limit. A short text whose uses
// of one long string reach it exactly is read, and is a definition, and one with a
// byte more has one finding, at the last use.
func TestLongTexts(t *testing.T) {
	t.Parallel()
	const last = "/entries/e126/triggers/0/cron/path"
	for _, way := range []struct{ how, before string }{ // what stands before the last use on its line
		{"scalar", "  e126: { triggers: [{ cron: { schedule: daily, "}, {"map", "  "}, {"merge", "  e126: { "},
	} {
		for _, version := range []bool{true, false} {
			name := fmt.Sprintf("%s, version %v", way.how, version)
			under, uses := repeated(t, way.how, version, maxWritten)
			if len(under) > maxBytes/8 || uses != 127 {
				t.Errorf("%s: the text has %d bytes and %d uses", name, len(under), uses)
			}
			res, found := Read("f", under)
			check(t, under, res, found)
			if got := sizeOf(res.Tree).written; got != maxWritten {
				t.Errorf("%s: read a value of %d bytes: %v", name, got, found)
			}
			loaded, foundLoading := Definition("f", under)
			if err := checkDefinition(res, found, loaded, foundLoading); err != nil || len(foundLoading) > 0 || (loaded.Definition != nil) != version {
				t.Errorf("%s: definition %v, %v, %v", name, loaded.Definition != nil, foundLoading, err)
			}

			over := bytes.Replace(under, []byte("compose: "), []byte("compose: c"), 1)
			res, found = Read("f", over)
			check(t, over, res, found)
			loaded, foundLoading = Definition("f", over)
			if err := checkDefinition(res, found, loaded, foundLoading); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			at := Position{bytes.Count(over, []byte("\n")), len(way.before) + 1}
			for _, found := range []diag.Diagnostics{found, foundLoading} {
				if len(found) != 1 || found[0].Code != diag.DefinitionTooLarge.String() || !strings.Contains(found[0].Message, "8 MiB") || found[0].Hint == "" ||
					found[0].Pointer != last || (Position{found[0].Line, found[0].Column}) != at {
					t.Errorf("%s: a byte over the limit: %+v, want one at %v", name, found, at)
				}
			}
		}
	}
}

// TestLongTextsWithoutAliases: a text of the largest size reaches the limit on what
// is written only with characters that JSON writes as escapes. Each reader counts for
// itself, so both are held to the limit, for a string and for a key.
func TestLongTextsWithoutAliases(t *testing.T) {
	t.Parallel()
	for form, frame := range map[string]string{"JSON": `{"a": "%s"}`, "YAML": "a: \"%s\"\n", "JSON key": `{"%s": ""}`, "YAML key": "? \"%s\"\n: ''\n"} {
		plain := fmt.Appendf(nil, frame, strings.Repeat("é", (maxBytes-len(frame)+2)/2))
		res, found := Read("", plain)
		check(t, plain, res, found)
		if len(found) > 0 {
			t.Errorf("%s of %d bytes: %v", form, len(plain), found)
		}
		around := len(`{"a":""}`)
		if strings.HasSuffix(form, "key") {
			around--
		}
		for more, want := range map[int]int{0: 0, 1: 1} {
			left := maxWritten - around
			long := strings.Repeat("<", left/6) + strings.Repeat("b", left%6+more)
			_, found := Read("", fmt.Appendf(nil, frame, long))
			if len(found) != want || want == 1 && (found[0].Code != diag.DefinitionTooLarge.String() || !strings.Contains(found[0].Message, "8 MiB") || len(found[0].Pointer) < 2 || found[0].Line != 1) {
				t.Errorf("%s, %d bytes over the limit: %d findings", form, more, len(found))
			}
		}
	}
}

// TestCounts holds what the reader counts of a text to the size of the value it
// returns, so that nothing a value holds goes uncounted. What it counts of the value
// as JSON is exact, and what loses in a merge is not in it.
func TestCounts(t *testing.T) {
	type count struct {
		text  string
		exact bool // whether every value read is in the tree and no merge key adds its steps
	}
	texts := map[string]count{
		"escapes":                  {"a: &a \"<\\\"\\n\\x01\\u2028\"\nb: *a\n", true},
		"a scalar and its aliases": {"a: &a abc\nb: *a\nc: [*a, *a]\n", true},
		"a map and its aliases":    {"a: &a {x: abc, y: 0x1F, z: [true, ]}\nb: *a\nc: {d: *a}\n", true},
		"a merge key":              {"a: &a {x: abc, y: 1.50}\nb: {<<: *a}\nc: {<<: [*a, {z: long}], x: d}\n", false},
		"JSON":                     {`{"a": "\u00e9", "b": [1.50, true, null, {"c/d": ""}], "e\"<": false, "f": [], "g": {}, "h": [[], [0, 1]]}`, true},
		"the same as YAML":         {"\"a\": \"\\u00e9\"\nb: [1.50, true, null, {c/d: ''}]\n'e\"<': false\nf: []\ng: {}\nh: [[], [0, 1]]\n", true},
		"lost first in a map":      {"a: &a {x: abc, y: 1.50}\nc: {<<: {x: [long, {<<: *a, z: 1}], w: 1}, x: d}\n", false},
		"lost in a list of maps":   {"c: {<<: [{x: 1}, {x: [2, 3], y: {z: 4}}, {y: 5, v: [6, 7]}], a: 1}\n", false},
	}
	for name, data := range fixtures(t) {
		if _, found := Read("", data); len(found) == 0 {
			texts[name] = count{string(data), !strings.Contains(string(data), "<<:")}
		}
	}
	for name, tc := range texts {
		r := &reading{}
		tree, _, _ := r.read([]byte(tc.text))
		if len(r.found) > 0 {
			t.Fatalf("%s: %v", name, r.found)
		}
		got, want := size{r.values, r.pointers, r.written}, sizeOf(tree)
		if got.values < want.values || got.pointers < want.pointers || got.written != want.written || tc.exact && got != want {
			t.Errorf("%s: counted %+v of a value of %+v", name, got, want)
		}
		// A merge key adds to the pointers alone, unless a member written inside it
		// loses to another: then that one is read and is not in the tree.
		if loses := name == "accept/merge-list.yaml" || strings.HasPrefix(name, "lost"); !loses && got.values != want.values {
			t.Errorf("%s: counted %+v of a value of %+v", name, got, want)
		}
	}
	r := &reading{}
	r.read([]byte("a: &a {x: a<c, y: 1.50}\nb: *a\nc: {<<: *a}\nd: 0x1F\n"))
	if got := (size{r.values, r.pointers, r.written}); got.values != 11 || got.written != len(`{"a":,"b":,"c":,"d":31}`)+3*len(`{"x":"a\u003cc","y":1.50}`) {
		t.Errorf("counted %+v", got)
	}
	t.Logf("%d texts", len(texts))
}

// TestWhereLimitsStand moves each of the three limits through one text, so that it
// is passed at every part in turn, and requires the same place of all three: that
// of the outermost alias or merge key that led to the part, or that of the part.
func TestWhereLimitsStand(t *testing.T) {
	const text = "a: &a {x: [1, 2]}\n" +
		"b:\n  c: *a\n" +
		"d: {<<: *a}\n" +
		"e: {<<: [*a]}\n" +
		"g: &g {<<: *a}\n" +
		"h: *g\n" +
		"i: &i [*a]\n" +
		"j: [0, *i]\n" +
		"k: {<<: {y: 3}}\n"
	want := map[string]Position{
		"": {1, 1}, "/a": {1, 1}, "/a/x": {1, 8}, "/a/x/0": {1, 12}, "/a/x/1": {1, 15},
		"/b": {2, 1},
		"/d": {4, 1}, "/d/<<": {4, 5},
		"/e": {5, 1}, "/e/<<": {5, 10},
		"/g": {6, 1}, "/g/<<": {6, 8},
		"/i": {8, 1}, "/j": {9, 1}, "/j/0": {9, 5},
		"/k": {10, 1}, "/k/<<": {10, 5}, "/k/y": {10, 10},
	}
	for prefix, use := range map[string]Position{
		"/b/c": {3, 3}, "/d/x": {4, 5}, "/e/x": {5, 10}, "/g/x": {6, 8}, "/h": {7, 1}, "/h/<<": {7, 1}, "/h/x": {7, 1}, "/i/0": {8, 8}, "/j/1": {9, 8},
	} {
		for _, inside := range []string{"", "/0", "/1", "/x", "/x/0", "/x/1", "/0/x", "/0/x/0", "/0/x/1"} {
			want[prefix+inside] = use
		}
	}
	whole := &reading{}
	if whole.read([]byte(text)); len(whole.found) > 0 {
		t.Fatal(whole.found)
	}
	seen := map[string]bool{}
	for name, limit := range map[string]struct {
		total   int
		message string
		start   func(left int) *reading
	}{
		"values":   {whole.values, "100,000 values", func(left int) *reading { return &reading{values: maxValues - left} }},
		"pointers": {whole.pointers, "32 MiB", func(left int) *reading { return &reading{pointers: maxPointers - left} }},
		"written":  {whole.written, "8 MiB", func(left int) *reading { return &reading{written: maxWritten - left} }},
	} {
		for left := range limit.total {
			r := limit.start(left)
			r.read([]byte(text))
			if len(r.found) != 1 || r.found[0].Code != diag.DefinitionTooLarge.String() || !strings.Contains(r.found[0].Message, limit.message) {
				t.Fatalf("%s, %d left: %+v", name, left, r.found)
			}
			f := r.found[0]
			exact := r.exact[0]
			seen[exact] = true
			if at, ok := want[exact]; !ok || at != (Position{f.Line, f.Column}) {
				t.Errorf("%s, %d left: %s stands at %d:%d, want %v", name, left, exact, f.Line, f.Column, at)
			}
		}
		r := limit.start(limit.total)
		if r.read([]byte(text)); len(r.found) > 0 {
			t.Errorf("%s at the limit: %+v", name, r.found)
		}
	}
	res, _ := Read("", []byte(text))
	for pointer := range res.Places.All() {
		if !seen[pointer] {
			t.Errorf("no limit was passed at %q", pointer)
		}
	}

	// The reader of JSON counts by itself, and every part stands at its own place.
	for left := range len(`{"a":"abc","b":1}`) {
		at := Position{1, 1} // the braces
		if left >= len(`{}"a":"abc"`) {
			at = Position{1, 14}
		} else if left >= len(`{}`) {
			at = Position{1, 2}
		}
		r := &reading{written: maxWritten - left}
		r.read([]byte(`{"a": "abc", "b": 1}`))
		if len(r.found) != 1 || (Position{r.found[0].Line, r.found[0].Column}) != at {
			t.Errorf("JSON, %d left: %+v, want one at %v", left, r.found, at)
		}
	}
}

// TestLongScalarsOfLosers: a member that loses to another in a merge is counted as a value
// and is no part of what the value comes to as JSON. So its text can be used often, and is
// looked at once however often that is.
func TestLongScalarsOfLosers(t *testing.T) {
	const uses = 2000
	members := func(value string) string {
		var b strings.Builder
		for i := range uses {
			fmt.Fprintf(&b, "k%d: %s, ", i, value)
		}
		return b.String()
	}
	for name, scalar := range map[string]string{
		"a number": "1" + strings.Repeat("_", 800) + "1", "a text": strings.Repeat("a", 800), "a text in quotes": `"` + strings.Repeat("<", 400) + `"`,
	} {
		// Each member of the merge key loses to one that is written in the map.
		text := "name: &v " + scalar + "\nx: {" + members("0") + "<<: {" + members("*v") + "}}\n"
		r := &reading{}
		y, root := yamlOf(t, r, text)
		if _, _, ok := y.value(root, Position{1, 1}, 1); !ok || len(r.found) > 0 {
			t.Fatalf("%s: %+v", name, r.found)
		}
		// The text itself and each 0, which has no anchor.
		if y.converted != 1+uses {
			t.Errorf("%s: %d scalars were converted, want %d", name, y.converted, 1+uses)
		}
		if want := 3 + 2*uses; r.values != want {
			t.Errorf("%s: %d values were counted, want %d", name, r.values, want)
		}
		if y.merged != 1+uses {
			t.Errorf("%s: %d steps of a merge were counted, want %d", name, y.merged, 1+uses)
		}

		// The control: with nothing to lose to, the members are part of the value, and
		// their texts count for what it comes to.
		wins := &reading{}
		w, winning := yamlOf(t, wins, "name: &v "+scalar+"\nx: {<<: {"+members("*v")+"}}\n")
		tree, _, ok := w.value(winning, Position{1, 1}, 1)
		if !ok || w.converted != 1 || wins.values != 3+uses || wins.written != sizeOf(tree).written {
			t.Errorf("%s, winning: %d converted, %d values, %d bytes, %+v", name, w.converted, wins.values, wins.written, wins.found)
		}
		if len(tree.(map[string]any)["x"].(map[string]any)) != uses {
			t.Errorf("%s, winning: a member is missing", name)
		}
	}

	// Members that lose are still held to the limit of values.
	many := strings.Repeat("- {k: 0, <<: {k: *v}}\n", maxValues/3+1)
	if _, found := Read("", []byte("name: &v 1\nx:\n"+many)); len(found) != 1 || found[0].Code != diag.DefinitionTooLarge.String() || !strings.Contains(found[0].Message, "100,000 values") {
		t.Errorf("over the limit: %+v", found)
	}
	// A long text that wins too often is past the limit of what the value comes to.
	if _, found := Read("", []byte("name: &v "+strings.Repeat("a", maxWritten/uses)+"\nx: {<<: {"+members("*v")+"}}\n")); len(found) != 1 || !strings.Contains(found[0].Message, "8 MiB") {
		t.Errorf("a long text that wins: %+v", found)
	}
	// One that is refused is refused at each use.
	if _, found := Read("", []byte("name: &v 010\nx: {k: 0, <<: {k: *v}}\n")); len(found) != 2 {
		t.Errorf("a refused one: %+v", found)
	}
}

// yamlOf returns the reader of a YAML text, and the root it is to read.
func yamlOf(t *testing.T, r *reading, text string) (*yamlReader, *yaml.Node) {
	t.Helper()
	r.text = newText([]byte(text))
	document, err := decode(newDecoder(r.text.data))
	if err != nil {
		t.Fatal(err)
	}
	return r.newYAMLReader(document.Content[0]), document.Content[0]
}

// TestCountsOfDefinitions holds what the reader counts of a definition to what the typed
// value comes to when it is written out. The reader never counts less, and the same where
// the text has no merge key, but for whole numbers, which the types write in full.
func TestCountsOfDefinitions(t *testing.T) {
	files := fixtures(t)
	for _, dir := range []string{"schema/accept", "valid/accept"} {
		for name, data := range corpus(t, dir) {
			files[name] = data
		}
	}
	files["merge keys"] = []byte("caravan: \"0.1\"\nname: shop\nentries: {a: &a {path: x, uses: [q]}, b: {<<: *a, path: y}, c: {<<: [*a, {path: z}]}}\nresources: {q: {type: queue, max_message_bytes: 1e9}}\ntargets: {t: {runtime: docker-compose}}\n")
	loaded, merging := 0, 0
	for name, data := range files {
		l, _ := Definition(name, data)
		if l.Definition == nil {
			continue
		}
		loaded++
		written, err := json.Marshal(l.Definition)
		if err != nil {
			t.Fatal(err)
		}
		back, found := Read("", written)
		if len(found) > 0 {
			t.Fatalf("%s: %v", name, found)
		}
		r := &reading{}
		r.read(data)
		got, want := size{r.values, r.pointers, r.written}, sizeOf(back.Tree)
		if got.values < want.values || got.pointers < want.pointers || got.written+7*want.values < want.written {
			t.Errorf("%s: counted %+v of a definition of %+v", name, got, want)
		}
		if strings.Contains(string(data), "<<:") {
			merging++
		} else if got.values != want.values || got.pointers != want.pointers {
			t.Errorf("%s merges nothing: counted %+v of a definition of %+v", name, got, want)
		}
	}
	t.Logf("%d definitions, %d with a merge key", loaded, merging)
	if loaded < 100 || merging == 0 {
		t.Error("too few")
	}
}
