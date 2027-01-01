package load

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// textWord finds what a marker can go into. A tag, a directive and the text of a
// comment are none of it.
var (
	textWord    = regexp.MustCompile(`(?m)^#.*$|^%.*$|^---.*$|![^\s,]*|<<|[\pL\pN_.+-]+`)
	isWord      = regexp.MustCompile(`^[\pL\pN_.+-]*[\pL\pN][\pL\pN_.+-]*$`)
	versionLine = regexp.MustCompile(`"?caravan"?: *[^,}\n]*`)
	saidWords   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|the key [^ ]+|\d+`)
)

// faultsIn returns the rules of the reader that refuse a text, as code and message
// without what the messages take from the text.
func faultsIn(text string) []string {
	r := &reading{}
	r.read([]byte(text))
	var out []string
	for _, d := range r.found {
		out = append(out, d.Code+": "+saidWords.ReplaceAllString(d.Message, "."))
	}
	slices.Sort(out)
	return out
}

// markText gives every word of a text a marker, the same one wherever the word is, so
// that an anchor and its aliases stay together. It returns the numbers of the markers,
// and of those that are in a key and not in the name of an anchor.
func markText(text string) (marked string, all, inKeys []int) {
	want := faultsIn(text)
	version := versionLine.FindString(text) // the version is said, whatever it is
	var words []string
	for _, w := range textWord.FindAllString(text, -1) {
		if isWord.MatchString(w) && w != "caravan" && !strings.Contains(version, w) && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	for n, w := range words {
		for _, instead := range slices.Concat(candidates(w, n), numberCandidates(w, n), []string{fmt.Sprintf("%s.%d", w, 907_000_000+n)}) {
			changed := textWord.ReplaceAllStringFunc(text, func(s string) string {
				if s == w {
					return instead
				}
				return s
			})
			if !slices.Equal(faultsIn(changed), want) {
				continue
			}
			text, all = changed, append(all, n)
			spelled := regexp.QuoteMeta(instead)
			asKey := regexp.MustCompile(`(^|[^&*\pL\pN_.+-])` + spelled + `["']?\s*:|\? ["'|>-]*\s*` + spelled)
			if asKey.MatchString(changed) {
				inKeys = append(inKeys, n)
			}
			break
		}
	}
	return text, all, inKeys
}

func indented(text string, by int) string {
	return regexp.MustCompile(`(?m)^(.)`).ReplaceAllString(text, strings.Repeat(" ", by)+"$1")
}

// inPlaces returns a text written as a value inside another one, by what is said of the
// place, with the pointer that each finding then has.
func inPlaces(name, text string) map[string]struct{ text, pointer string } {
	type in = struct{ text, pointer string }
	if strings.HasSuffix(name, ".json") {
		return map[string]in{
			"below a secret":               {`{"secrets": {"own": {"path": ` + text + `}}}`, "/secrets/own"},
			"below a secret, with version": {`{"caravan": "0.1", "secrets": {"own": {"path": ` + text + `}}}`, "/secrets/own"},
		}
	}
	return map[string]in{
		"below a secret":               {"secrets:\n  own:\n    path:\n" + indented(text, 6), "/secrets/own"},
		"below a secret, with version": {"caravan: \"0.1\"\nsecrets:\n  own:\n    path:\n" + indented(text, 6), "/secrets/own"},
		"with an anchor":               {"base: &base0\n" + indented(text, 2), "/base"},
		"with an anchor and a version": {"caravan: \"0.1\"\nbase: &base0\n" + indented(text, 2), "/base"},
		"in a merge key":               {"base:\n  <<:\n    more:\n" + indented(text, 6), "/base"},
		"where a list belongs, shared": {"entries:\n  web:\n    triggers: &base0\n" + indented(text, 6), "/entries/web/triggers"},
	}
}

// wholeTexts are the fixtures whose fault is one of the whole text. As a part of
// another text they would have none, or another one.
var wholeTexts = []string{
	"comments-only.yaml", "document-after-document-end.yaml", "document-marker-at-the-end.yaml", "empty-document-first.yaml", "empty.yaml",
	"null.json", "null.yaml", "root-list.json", "root-list.yaml", "root-scalar.json", "root-scalar.yaml", "second-document.yaml",
	"second-document-not-valid.yaml", "text-after-document-end.yaml", "text-after-flow-list.yaml", "text-after-flow-map.yaml", "unfinished-map-after-a-document.yaml",
	"yaml-1-2.yaml",
}

// TestWhatTheReaderShows marks every fixture that the reader refuses. As it is, no value
// and no name of an anchor is said. Below a secret, in a value with an anchor and in a
// merge key no key is said either, and each finding is at the last place that may be.
func TestWhatTheReaderShows(t *testing.T) {
	cases, marked, seen, notInside := 0, 0, map[string]bool{}, []string{}
	files := fixtures(t)
	for _, name := range names(files) {
		if faults := faultsIn(string(files[name])); len(faults) == 0 || strings.HasPrefix(name, "bytes/") {
			continue
		}
		text, all, inKeys := markText(string(files[name]))
		want := faultsIn(text)
		marked += len(all)
		for _, f := range want {
			seen[f] = true
		}
		cases++
		nothingLeaks(t, name, text, slices.DeleteFunc(slices.Clone(all), func(n int) bool { return slices.Contains(inKeys, n) }))

		inside := inPlaces(name, text)
		for _, place := range slices.Sorted(maps.Keys(inside)) {
			c := inside[place]
			if !slices.Equal(faultsIn(c.text), want) {
				if base := name[strings.Index(name, "/")+1:]; !slices.Contains(notInside, base) {
					notInside = append(notInside, base)
				}
				if slices.Contains(wholeTexts, name[strings.Index(name, "/")+1:]) {
					continue
				}
				t.Errorf("%s, %s: made for %q, and refused by %q\n%s", name, place, want, faultsIn(c.text), c.text)
				continue
			}
			cases++
			for _, d := range nothingLeaks(t, name+", "+place, c.text, all) {
				if d.Pointer != c.pointer && d.Pointer != "" {
					t.Errorf("%s, %s: a finding at %q", name, place, d.Pointer)
				}
			}
		}
	}
	t.Logf("%d markers in %d cases for %d rules: %q", marked, cases, len(seen), slices.Sorted(maps.Keys(seen)))
	if slices.Sort(notInside); !slices.Equal(notInside, slices.Sorted(slices.Values(wholeTexts))) {
		t.Errorf("faults of a whole text: %q", notInside)
	}
}

// TestWithheld has the cases that are easy to get wrong, each with the words that may
// not be said of it. The words are looked for in any letter case and with any
// separators.
func TestWithheld(t *testing.T) {
	const start = "caravan: \"0.1\"\nname: shop\nentries: { api: {} }\ntargets: { local: { runtime: docker-compose } }\n"
	type said struct{ pointer, message, hint string }
	const secretRule = `the keys here are "from", "id" and "name"`
	for name, c := range map[string]struct {
		text  string
		never []string
		want  []said
	}{
		"a text where a secret belongs": {
			"secrets: { stripe: hunter-Two }\n", []string{"hunter two"},
			[]said{{"/secrets/stripe", `the secret "stripe" must be a map, not a text`, "write it as a map, with each key and its value"}}},
		"a number where a secret belongs": {
			"secrets: { stripe: 90210 }\n", []string{"90210"},
			[]said{{"/secrets/stripe", `the secret "stripe" must be a map, not a number`, "write it as a map, with each key and its value"}}},
		"a name that would be mended by its case": {
			"secrets: { stripe: { name: hunter-two } }\n", []string{"hunter two"},
			[]said{{"/secrets/stripe/name", `"name" of the secret "stripe" does not take the value it has: a setting name is a capital letter or "_", then capital letters, digits or "_"`, `write a setting name such as "DATABASE_URL"`}}},
		"a number as an id": {
			"secrets: { stripe: { id: 90210 } }\n", []string{"90210"},
			[]said{{"/secrets/stripe/id", `"id" of the secret "stripe" must be text, not a number`, "put it in quotes"}}},
		"a password that a known key reads as an alias": {
			"password: &p Hunter-Two\ndefault_target: *p\n", []string{"hunter two"},
			[]said{
				{"/default_target", `"default_target" does not take the value it has: a name here is a lowercase letter, then lowercase letters, digits, "_" or "-"`, ""},
				{"/password", `unknown key "password" in the definition`, ""},
			}},
		"an anchor that does not exist": {"password: *Hunter-Two\n", []string{"hunter two"}, []said{
			{"", "the file is not valid YAML: an alias stands here for an anchor that the file does not have before it", ""}}},
		"an unknown key below a secret": {
			"secrets: { stripe: { from: env, hunter-two: 1 } }\n", []string{"hunter two"},
			[]said{{"/secrets/stripe", `unknown key in the secret "stripe"`, "remove it: " + secretRule}}},
		"two unknown keys below a secret": {
			"secrets: { stripe: { from: env, hunter-two: 1, hunter-three: 1 } }\n", []string{"hunter two", "hunter three"},
			[]said{
				{"/secrets/stripe", `unknown key in the secret "stripe"`, "remove it: " + secretRule},
				{"/secrets/stripe", `unknown key in the secret "stripe"`, "remove it: " + secretRule},
			}},
		"a map with a key inside it, below a secret": {
			"secrets: { stripe: { id: { hunter-two: 1 } } }\n", []string{"hunter two"},
			[]said{{"/secrets/stripe/id", `"id" of the secret "stripe" must be text, not a map`, ""}}},
		"an alias as a key": {
			"seams: { *text : 7 }\n", []string{"hunter two"},
			[]said{
				{"/name", `"name" does not take the value it has`, ""},
				{"/seams", "this key cannot be the name of a wagon", ""},
			}},
		// Two controls: what stands at an ordinary place is still said, and so is the
		// name of a secret, which the rest of the definition speaks of it by.
		"an ordinary value": {
			"resources: { jobs: { type: queue, retention: 4 days } }\n", nil,
			[]said{{"/resources/jobs/retention", `"retention" of the resource "jobs" cannot be "4 days": a duration is a whole number above 0 and one of the units s, m, h and d`, ""}}},
		"the name of a secret": {
			"secrets: { Hunter: { from: env } }\n", nil,
			[]said{{"/secrets/Hunter", `"Hunter" cannot be the name of a secret`, `write "hunter"`}}},
		// The name of an entry is its own, whatever is an alias further in.
		"an entry with an alias in it": {
			"resources: { db: &r { type: db.sql } }\nseams: { billing: { provider: *r } }\n", nil,
			[]said{
				{"/seams/billing", `"billing" cannot be the name of a wagon`, "an anchor, an alias"},
			}},
	} {
		text := start + c.text
		if strings.Contains(c.text, "*text") {
			text = strings.Replace(text, "name: shop", "name: &text Hunter-Two", 1)
		}
		_, inRead := Read("", []byte(text))
		_, found := Definition("", []byte(text))
		for _, d := range slices.Concat(inRead, found) {
			for _, word := range c.never {
				if strings.Contains(squeezed(d.Message)+"\n"+squeezed(d.Hint)+"\n"+squeezed(d.Pointer), squeezed(word)) {
					t.Errorf("%s: %q is said in %+v", name, word, d)
				}
			}
		}
		var got []said
		for _, d := range found {
			got = append(got, said{d.Pointer, d.Message, d.Hint})
		}
		slices.SortFunc(got, func(a, b said) int { return strings.Compare(a.pointer+" "+a.message, b.pointer+" "+b.message) })
		if len(got) != len(c.want) {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		for i, w := range c.want {
			if g := got[i]; g.pointer != w.pointer || !strings.HasPrefix(g.message, w.message) || !strings.Contains(g.hint, w.hint) {
				t.Errorf("%s: %+v, want %+v", name, g, w)
			}
		}
	}
}

// TestValuesNotSaid: each scalar that the reader refuses says what is wrong with it and
// where, and not what it is, at an ordinary place too.
func TestValuesNotSaid(t *testing.T) {
	refused := map[string]string{
		"-.inf": "the number here is not finite", "09071": "the integer here has a zero as its first digit",
		"9071e9071": "the number here is too large", "9071e-9071": "the number here is too close to zero",
		"9071" + strings.Repeat("1", maxDigits): "the number here has more than 1,000 digits",
		"9071-01-02":                            "a date stands here without quotes",
	}
	for _, version := range []string{"", "caravan: \"0.1\"\n", "caravan: \"0.2\"\n"} {
		for place, pointer := range map[string]string{
			"password: VALUE\n": "/password", "secrets: { stripe: { path: VALUE } }\n": "/secrets/stripe",
			"secrets: { stripe: { id: VALUE } }\n": "/secrets/stripe/id", "name: VALUE\n": "/name",
		} {
			for value, message := range refused {
				text := version + strings.Replace(place, "VALUE", value, 1)
				_, inRead := Read("", []byte(text))
				_, found := Definition("", []byte(text))
				if !slices.Equal(inRead, found) {
					t.Errorf("%q: %+v, and loading %+v", text, inRead, found)
				}
				found = slices.DeleteFunc(found, func(d diag.Diagnostic) bool { return d.Pointer == "/caravan" })
				if len(found) != 1 || found[0].Message != message || found[0].Pointer != pointer || strings.Contains(squeezed(found[0].Hint), "9071") || strings.Contains(found[0].Hint, ".inf") {
					t.Errorf("%.80q: %+v", text, found)
				}
			}
		}
	}
	// The library takes a sign after the prefix for a part of the number, and the reader does
	// not. An anchor makes the hint the rule, which repeats no more of the text.
	for value, digits := range map[string]string{"0o-4711": "4711", "0b-1": "0b", "0b+1": "0b"} {
		for anchor, hint := range map[string]string{"": quoteNumber, "&here ": numberRule} {
			_, found := Read("", []byte("password: "+anchor+value+"\n"))
			if len(found) != 1 || found[0].Message != "the number here cannot be read" || found[0].Pointer != "/password" || !strings.HasPrefix(found[0].Hint, hint) {
				t.Errorf("%s%s: %+v", anchor, value, found)
			}
			for _, d := range found {
				if said := d.Message + "\n" + d.Hint + "\n" + d.Pointer; strings.Contains(said, value) || strings.Contains(said, digits) || strings.Contains(said, value[:2]) {
					t.Errorf("%s%s: it is said in %+v", anchor, value, d)
				}
			}
		}
	}
	for text, want := range map[string]string{"9071\n": "not a number", "hunter\n": "not a text", "true\n": "not a truth value", "[hunter]\n": "not a list"} {
		if _, found := Read("", []byte(text)); len(found) != 1 || found[0].Message != "the definition must be a map, "+want {
			t.Errorf("%q: %+v", text, found)
		}
	}
}

// TestUnfinishedMap: a map without an end in the first of two documents is a fault of
// syntax. In the second it is not looked at, since a second document is refused
// whatever is in it. Neither text gives a value.
func TestUnfinishedMap(t *testing.T) {
	files := fixtures(t)
	for name, code := range map[string]diag.Code{
		"reject/unfinished-map-before-a-document.yaml": diag.DefinitionSyntax,
		"reject/unfinished-map-after-a-document.yaml":  diag.DefinitionMultipleDocuments,
	} {
		read, inRead := Read("", files[name])
		loaded, found := Definition("", files[name])
		if len(inRead) != 1 || inRead[0].Code != code.String() || !slices.Equal(inRead, found) {
			t.Errorf("%s: %+v, and loading %+v", name, inRead, found)
		}
		if read.Tree != nil || loaded.Tree != nil || loaded.Definition != nil {
			t.Errorf("%s gives a value", name)
		}
	}
}

// TestDigitKeys: a map can stand where a list belongs, with a key that looks like the
// number of an item. Where that key is shared text it is withheld, as any other is.
func TestDigitKeys(t *testing.T) {
	const start = "caravan: \"0.1\"\nname: demo\ntargets: {local: {runtime: docker-compose}}\n"
	for name, c := range map[string]struct {
		text, digits string
		want         []string // the pointers of the findings
	}{
		"a key below a secret, read where callers belong": {
			"secrets: {s: {id: &p {4711: x}}}\nseams: {W: {callers: *p}}\n", "4711", []string{"/seams/W/callers", "/secrets/s/id"}},
		"a text below a secret, read where triggers belong": {
			"secrets: {s: {name: &a {\"4929123456789012\": 010}}}\nentries: {web: {triggers: *a}}\n", "4929123456789012", []string{"/entries/web/triggers", "/secrets/s/name"}},
		"an id of a secret, as a key where uses belong": {
			"secrets: {s: {id: &p '4711'}}\nentries: {web: {uses: {*p : 2020-01-01}}}\n", "4711", []string{"/entries/web/uses"}},
		"a merge key where triggers belong": {
			"entries: {web: {triggers: {<<: {4711: x}}}}\n", "4711", []string{"/entries/web/triggers"}},
		"an anchor at the place itself": {
			"resources: {db: {type: db.sql, extensions: &e {4711: x}}}\n", "4711", []string{"/resources/db/extensions"}},
	} {
		text := start + c.text
		_, inRead := Read("", []byte(text))
		_, found := Definition("", []byte(text))
		var pointers []string
		for _, d := range slices.Concat(inRead, found) {
			if strings.Contains(squeezed(d.Message)+"\n"+squeezed(d.Hint)+"\n"+d.Pointer, c.digits) {
				t.Errorf("%s: the key is said in %+v", name, d)
			}
		}
		for _, d := range found {
			pointers = append(pointers, d.Pointer)
		}
		slices.Sort(pointers)
		if !slices.Equal(pointers, c.want) {
			t.Errorf("%s: findings at %q, want %q", name, pointers, c.want)
		}
	}

	// Two controls: the number of an item is said, in a shared list too, and so is such a
	// key where it is its place's own.
	for text, pointer := range map[string]string{
		"entries: {web: {uses: &u [a, 010]}}\n":   "/entries/web/uses/1",
		"entries: {web: {uses: {4711: 010}}}\n":   "/entries/web/uses/4711",
		"entries: {web: {uses: [a, {b: 010}]}}\n": "/entries/web/uses/1/b",
	} {
		_, found := Definition("", []byte(start+text))
		if len(found) == 0 || found[len(found)-1].Pointer != pointer {
			t.Errorf("%q: %+v, want one at %s", text, found, pointer)
		}
	}
}
