package load

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// This file holds the hints to one rule: a hint tells an edit only when what the
// author wrote keeps its meaning. Where someone has to choose, it leaves the choice.

const goodDefinition = `caravan: "0.1"
name: shop
entries: { api: {} }
targets: { local: { runtime: docker-compose } }
`

// TestSeveralDocuments: a text of several documents may have the definition in any
// of them. The hint is the same for all, and nothing in it says what to take out. The
// first document is not judged as the definition, whatever it is and however it is
// written: nothing else is found, and the version is unknown.
func TestSeveralDocuments(t *testing.T) {
	const (
		hint  = "keep the definition you want to use in this file as a single document"
		more  = "the file goes on after the end of its one document"
		other = "caravan: \"0.1\"\nname: other\nentries: { api: {} }\ntargets: { local: { runtime: docker-compose } }\n"
	)
	if l, found := Definition("", []byte(goodDefinition)); len(found) > 0 || l.Definition == nil {
		t.Fatal(found)
	}
	ends := func(mark string) string {
		return fmt.Sprintf("this %q ends a document that holds nothing, and the file goes on after it", mark)
	}
	inJSON := asJSON(t, map[string]any{"caravan": "0.1", "name": "shop"})
	cases := []struct {
		text         string
		line, column int
		message      string
	}{
		// Nothing is written in the first document.
		{"---\n---\n" + goodDefinition, 2, 1, ends("---")},
		{"---\r\n---\r\n" + goodDefinition, 2, 1, ends("---")},
		{"\ufeff---\n---\n" + goodDefinition, 2, 1, ends("---")},
		{"# a\n---\n# b\n\n# c\n---\n" + goodDefinition, 6, 1, ends("---")},
		{"--- # a\n--- # b\n" + goodDefinition, 2, 1, ends("---")},
		{"%YAML 1.1\n---\n---\n" + goodDefinition, 3, 1, ends("---")},
		{"---\n---\n---\n" + goodDefinition, 2, 1, ends("---")},
		{"---\n...\n" + goodDefinition, 2, 1, ends("...")},
		{"---\n# a\n...\n# b\n---\n" + goodDefinition, 3, 1, ends("...")},
		{"---\n...\n%YAML 1.1\n---\n" + goodDefinition, 2, 1, ends("...")},
		{"---\n%YAML 1.1\n---\n" + goodDefinition, 3, 1, ends("---")},
		{"---\n---\na: [\n", 2, 1, ends("---")}, // what follows need not be readable
		// Something is, and it is no definition.
		{"~\n---\n" + goodDefinition, 2, 1, more},
		{"--- null\n---\n" + goodDefinition, 2, 1, more},
		{"--- &a\n---\n" + goodDefinition, 2, 1, more},
		{"[]\n---\n" + goodDefinition, 2, 1, more},
		{"[1, b]\n---\n" + goodDefinition, 2, 1, more},
		{"word\n---\n" + goodDefinition, 2, 1, more},
		{"\"\"\n---\n" + goodDefinition, 2, 1, more},
		{"- a\n- b\n---\n" + goodDefinition, 3, 1, more},
		// It is a definition of no version, half of one, or a whole one.
		{"{}\n---\n" + goodDefinition, 2, 1, more},
		{"name: shop\n---\n" + goodDefinition, 2, 1, more},
		{"caravan: \"0.1\"\nname: shop\n---\n" + goodDefinition, 3, 1, more},
		{"caravan: \"0.1\"\nname: shop\n...\n%YAML 1.1\n---\n" + goodDefinition, 4, 1, more},
		{goodDefinition + "---\n" + other, 5, 1, more},
		{other + "---\n" + goodDefinition, 5, 1, more},
		{"---\n" + goodDefinition + "---\n" + other, 6, 1, more},
		{goodDefinition + "---\n", 5, 1, more},
		{goodDefinition + "...\nword\n", 6, 1, more},
		{goodDefinition + "---\na: [\n", 5, 1, more},
		// It is a definition with a fault.
		{"caravan: \"0.2\"\n---\n" + goodDefinition, 2, 1, more},
		{"{\"caravan\":\"0.2\"}\n---\n" + goodDefinition, 2, 1, more},
		{"{\"caravan\":\"0.2\"}\n...\n---\n" + goodDefinition, 3, 1, more},
		{"caravan: 0.1\n---\n" + goodDefinition, 2, 1, more},
		{"{\"caravan\":0.1}\n---\n" + goodDefinition, 2, 1, more},
		{"{\"caravan\":0.1}\n...\n---\n" + goodDefinition, 3, 1, more},
		{"name: a\nname: b\n---\n" + goodDefinition, 3, 1, more},
		{"{\"name\":1,\"name\":2}\n---\n" + goodDefinition, 2, 1, more},
		{"{\"name\":1,\"name\":2}\n...\n---\n" + goodDefinition, 3, 1, more},
		{strings.Repeat("name: a\n", 150) + "---\n" + goodDefinition, 151, 1, more},
		{"a: !!str 1\n80: 010\nb: &b [*b]\n---\n" + goodDefinition, 4, 1, more},
		{"a: " + strings.Repeat("[", 100) + strings.Repeat("]", 100) + "\n---\n" + goodDefinition, 2, 1, more},
		{"caravan: \"0.1\"\nname: shop\nentries: 1\nentry: 2\n---\n" + goodDefinition, 5, 1, more}, // for the schema
		{"{\"caravan\":\"0.1\",\"entries\":1}\n---\n" + goodDefinition, 2, 1, more},
		{"{\"caravan\":\"0.1\",\"entries\":1}\n...\n---\n" + goodDefinition, 3, 1, more},
		{"caravan: \"0.2\"\n---\na: [\n", 2, 1, more},
		{"{\"caravan\":\"0.2\"}\n---\na: [\n", 2, 1, more},
		// JSON is followed by more.
		{string(inJSON) + "\n---\n" + goodDefinition, 2, 1, more},
		{string(inJSON) + "\n" + goodDefinition, 2, 1, more},
		{string(inJSON) + "\n" + string(inJSON), 2, 1, more},
		{string(inJSON) + " word\n", 1, len(inJSON) + 2, more},
		{"[]\n" + string(inJSON), 2, 1, more},
	}
	t.Logf("%d cases", len(cases))
	for _, c := range cases {
		want := []finding{{"definition.multiple-documents", "", c.line, c.column, c.message, hint}}
		read, found := Read("", []byte(c.text))
		if got := findings(found); !slices.Equal(got, want) || read.Tree != nil || read.Version != VersionUnknown {
			t.Errorf("Read of %q: version class %d, tree %v,\n%+v\nwant\n%+v", c.text, read.Version, read.Tree, got, want)
		}
		l, found := Definition("", []byte(c.text))
		if got := findings(found); !slices.Equal(got, want) || l.Definition != nil || l.Tree != nil || l.Version != VersionUnknown {
			t.Errorf("Definition of %q: version class %d, tree %v,\n%+v\nwant\n%+v", c.text, l.Version, l.Tree, got, want)
		}
		for _, d := range found {
			for _, word := range []string{"remove", "delete", "take out", "from here"} {
				if strings.Contains(d.Hint, word) {
					t.Errorf("%q: the hint says what to remove: %q", c.text, d.Hint)
				}
			}
		}
	}
}

// TestVersionHints: quotes are proposed for the version only where what stands
// between them is what the author wrote, and is the version read. For any other
// value the hint says what a version is and which one is read.
func TestVersionHints(t *testing.T) {
	const (
		notString = "definition.version-not-string"
		rule      = `the version is a string, and the one this Caravan reads is "0.1"`
		quotes    = `put it in quotes: "0.1"`
	)
	type want struct{ code, hint string }
	both := map[string]want{ // written the same way in YAML and in JSON
		"0.1": {notString, quotes},
		"0.2": {notString, rule}, "1e-1": {notString, rule}, "0.10": {notString, rule}, "0.1e0": {notString, rule},
		"1": {notString, rule}, "-0.1": {notString, rule}, "16": {notString, rule},
		"true": {notString, rule}, "null": {notString, rule},
		"[]": {notString, rule}, "[0.1]": {notString, rule}, "{}": {notString, rule}, `{"caravan": 0.1}`: {notString, rule},
		`"0.2"`: {"definition.unsupported-version", `the version it reads is "0.1"`},
	}
	yamlOnly := map[string]want{
		".1": {notString, rule}, "+0.1": {notString, rule}, "00.1": {notString, rule}, "0_0.1": {notString, rule},
		"~": {notString, rule}, "": {notString, rule}, "\n  - 0.1": {notString, rule},
		"&v 0.1": {notString, rule + "; " + display.EditReachesFurther}, "&v 0.2": {notString, rule + "; " + display.EditReachesFurther},
	}
	test := func(text string, want want) {
		_, found := Read("", []byte(text))
		if len(found) != 1 || found[0].Code != want.code || found[0].Hint != want.hint || found[0].Pointer != "/caravan" {
			t.Errorf("%q: %+v, want %+v", text, found, want)
		}
	}
	for value, want := range both {
		test("{\"name\": 0.1, \"caravan\": "+value+", \"port\": 0.1}", want)
		test("name: 0.1\ncaravan: "+value+"\nport: 0.1\n", want)
	}
	for value, want := range yamlOnly {
		test("name: 0.1\ncaravan: "+value+"\nport: 0.1\n", want)
	}
	// A merged member that loses is not the version, and one that is brought in is.
	test("<<: {caravan: 0.1}\ncaravan: 0.2\n", want{notString, rule})
	test("<<: {caravan: 0.1}\nname: shop\n", want{notString, rule + "; " + display.EditReachesFurther})
	test("caravan: .1\n<<: {caravan: 0.1}\n", want{notString, rule})
	// Of a key that is there twice the first counts, and the hint is about how that one
	// is written, whatever the second is.
	for first, want := range map[string]want{"0.1": both["0.1"], "0.2": both["0.2"], ".1": yamlOnly[".1"]} {
		for _, second := range []string{"0.1", "1", ".1", "true", `"0.1"`, "[1]"} {
			texts := []string{"caravan: " + first + "\ncaravan: " + second + "\n"}
			if first != ".1" && second != ".1" {
				texts = append(texts, "{\"caravan\": "+first+",\n\"caravan\": "+second+"}")
			}
			for _, text := range texts {
				read, found := Read("", []byte(text))
				if len(found) != 2 || found[0].Code != want.code || found[0].Hint != want.hint || found[0].Line != 1 ||
					found[1].Code != diag.DefinitionDuplicateKey.String() || found[1].Line != 2 || read.Version != VersionNotString {
					t.Errorf("%q: version class %d, %+v, want first %+v", text, read.Version, found, want)
				}
			}
		}
	}
}

// TestLeadingZeros holds what is refused to the words of the rule: a decimal integer
// of more than one digit whose first digit is a zero, and nothing else.
func TestLeadingZeros(t *testing.T) {
	for _, s := range []string{"010", "-010", "+010", "0_7", "0_1_0", "00", "-00", "08", "0123456789", "0" + strings.Repeat("9", 40)} {
		_, found := Read("", []byte("a: "+s+"\n"))
		if len(found) != 1 || found[0].Hint != leadingZero().hint || found[0].Message != "the integer here has a zero as its first digit" {
			t.Errorf("%s: %+v", s, found)
		}
	}
	for _, s := range []string{"0", "-0", "+0", "0.25", "0.0", "00.5", "08.5", "-08.5", "01e2", "0o17", "-0o17", "0x1F", "0x01", "0b01", "10", "1_0"} {
		read, found := Read("", []byte("a: "+s+"\n"))
		if len(found) > 0 {
			t.Errorf("%s: %+v", s, found)
		} else if _, ok := read.Tree.(map[string]any)["a"].(json.Number); !ok {
			t.Errorf("%s is read as %#v", s, read.Tree)
		}
	}
}

// TestRepairs does what a hint shows, where it shows a text to write. The text
// the author wrote must then be there as it was.
func TestRepairs(t *testing.T) {
	made := 0
	repaired := func(text, written, want string) any {
		t.Helper()
		_, found := Read("", []byte(text))
		if len(found) != 1 {
			t.Fatalf("%q: %+v", text, found)
		}
		_, shown, ok := strings.Cut(found[0].Hint, ": ")
		var said string
		if !ok || json.Unmarshal([]byte(shown), &said) != nil || said != want {
			t.Errorf("%q: the hint shows %q, want %q: %s", text, said, want, found[0].Hint)
			return nil
		}
		made++
		if !strings.HasPrefix(written, `"`) {
			text = strings.Replace(text, written, shown, 1)
		} else { // the escape goes into the quotes that are there
			text = strings.Replace(text, want, strings.Trim(shown, `"`), 1)
		}
		r := &reading{} // Read would judge the version too
		tree, _, _ := r.read([]byte(text))
		if len(r.found) > 0 {
			t.Errorf("mended, %q: %+v", text, r.found)
		}
		return tree
	}
	for _, key := range []string{"80", "true", "~", "null", "1.50", "0x1F", "1_000", "2026-12-25", ".inf", "010"} {
		if tree, _ := repaired(key+": a\n", key, key).(map[string]any); tree[key] != "a" {
			t.Errorf("the key %s: %v", key, tree)
		}
	}
	// The hint for a date does not repeat it, and says what to do with it.
	for _, date := range []string{"2026-12-25", "2026-12-25T10:00:00Z", "2026-12-25 10:00:00"} {
		_, found := Read("", []byte("a: "+date+"\n"))
		if len(found) != 1 || found[0].Hint != putInQuotes {
			t.Errorf("the date %s: %+v", date, found)
		}
		if res, found := Read("", []byte("a: \""+date+"\"\n")); len(found) > 0 || res.Tree.(map[string]any)["a"] != date {
			t.Errorf("the date %s in quotes: %v, %+v", date, res.Tree, found)
		}
	}
	for _, c := range []rune{0, 7, 0x1b, 0x7f, 0x85, 0x9f, 0x2028, 0x2029, 0xfeff, 0xfffe, 0xffff} {
		if tree, _ := repaired("a: \"x"+string(c)+"y\"\n", `"`, string(c)).(map[string]any); tree["a"] != "x"+string(c)+"y" {
			t.Errorf("U+%04X: %q", c, tree)
		}
	}
	for _, text := range []string{"caravan: 0.1\n", `{"caravan": 0.1}`} {
		if tree, _ := repaired(text, "0.1", "0.1").(map[string]any); tree["caravan"] != "0.1" {
			t.Errorf("%q: %v", text, tree)
		}
	}
	t.Logf("%d hints followed", made)
}
