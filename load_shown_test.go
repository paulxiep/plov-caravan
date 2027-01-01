package caravan_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/load"
)

// The tests here look, through the public call, for a text of the file in what is said of
// it: in the message, the hint and the pointer of every diagnostic, in any letter case and
// with any separators in it.

func said(d caravan.Diagnostic) string {
	return bare(d.Message) + "\n" + bare(d.Hint) + "\n" + bare(d.Pointer)
}

// TestLoadShowsNoDigitKey: a map can stand where a list belongs, with a key that looks like
// the number of an item. Where that key is written elsewhere, or below a secret, it is not
// said, and the pointer ends above it.
func TestLoadShowsNoDigitKey(t *testing.T) {
	const rest = "name: demo\ntargets: { local: { runtime: docker-compose } }\n"
	for name, c := range map[string]struct {
		text, digits string
		want         []string // the pointers of the diagnostics
	}{
		"a key below a secret, read where callers belong": {
			"secrets: { s: { id: &p { 4711: x } } }\nseams: { W: { callers: *p } }\n", "4711", []string{"/seams/W/callers", "/secrets/s/id"}},
		"a text below a secret, read where triggers belong": {
			"secrets: { s: { name: &a { \"4929123456789012\": 010 } } }\nentries: { web: { triggers: *a } }\n", "4929123456789012", []string{"/entries/web/triggers", "/secrets/s/name"}},
		"an id of a secret, as a key where uses belong": {
			"secrets: { s: { id: &p '4711' } }\nentries: { web: { uses: { *p : 2020-01-01 } } }\n", "4711", []string{"/entries/web/uses"}},
		"a merge key where triggers belong": {
			"entries: { web: { triggers: { <<: { 4711: x } } } }\n", "4711", []string{"/entries/web/triggers"}},
		"an anchor at the place itself": {
			"resources: { db: { type: db.sql, extensions: &e { 4711: x } } }\n", "4711", []string{"/resources/db/extensions"}},
	} {
		for _, version := range []string{"", stated} {
			d, ds := loadText(version + rest + c.text)
			var pointers []string
			for _, f := range ds {
				pointers = append(pointers, f.Pointer)
				if strings.Contains(said(f), c.digits) {
					t.Errorf("%s: the key is said in %+v", name, f)
				}
			}
			if d != nil || !sameLines(pointers, c.want) {
				t.Errorf("%s, version %q: a definition: %t, diagnostics at %q, want %q", name, version, d != nil, pointers, c.want)
			}
		}
	}

	// The controls: the number of an item is said, in a shared list too, and so is such a key
	// where it is written at its own place.
	for text, pointer := range map[string]string{
		"entries: { web: { uses: &u [ a, 010 ] } }\n":     "/entries/web/uses/1",
		"entries: { web: { uses: { 4711: 010 } } }\n":     "/entries/web/uses/4711",
		"entries: { web: { uses: [ a, { b: 010 } ] } }\n": "/entries/web/uses/1/b",
	} {
		for _, version := range []string{"", stated} {
			if _, ds := loadText(version + rest + text); len(ds) == 0 || ds[len(ds)-1].Pointer != pointer {
				t.Errorf("%q: %+v, want one at %s", version+text, ds, pointer)
			}
		}
	}
}

// TestLoadShowsNoRefusedNumber has each way in which a number is refused, and a date, as the
// value of a key that no format has, below a secret, and at an ordinary place. The message
// says what is wrong, and nothing says what is written.
func TestLoadShowsNoRefusedNumber(t *testing.T) {
	for value, message := range map[string]string{
		"-.inf":                            "the number here is not finite",
		"04711":                            "the integer here has a zero as its first digit",
		"4711e4711":                        "the number here is too large",
		"4711e-4711":                       "the number here is too close to zero",
		"4711" + strings.Repeat("1", 1000): "the number here has more than 1,000 digits",
		// The sign stands after the prefix, which one reader of numbers takes and another not.
		"0o-4711":    "the number here cannot be read",
		"4711-01-02": "a date stands here without quotes",
	} {
		for place, pointer := range map[string]string{
			"password: VALUE\n": "/password", "secrets: { stripe: { path: VALUE } }\n": "/secrets/stripe",
			"secrets: { stripe: { id: VALUE } }\n": "/secrets/stripe/id", "name: VALUE\n": "/name",
		} {
			for _, version := range []string{"", stated} {
				d, ds := loadText(version + strings.Replace(place, "VALUE", value, 1))
				if d != nil || len(ds) != 1 || ds[0].Code != "definition.unsupported-value" || ds[0].Message != message || ds[0].Pointer != pointer {
					t.Errorf("%.40s at %s, version %q: a definition: %t, diagnostics %+v", value, pointer, version, d != nil, ds)
				}
				for _, f := range ds {
					if strings.Contains(said(f), "4711") || strings.Contains(f.Message+f.Hint, ".inf") {
						t.Errorf("%.40s at %s: it is said in %+v", value, pointer, f)
					}
				}
			}
		}
	}
}

// TestLoadShowsNoSharedText has one fault at a time whose text has an anchor, so that it
// could be read in another place as well. The diagnostic is the one of the same text without
// the anchor, less what is written. The pointer ends above a key with an anchor.
func TestLoadShowsNoSharedText(t *testing.T) {
	long := strings.Repeat("a", 64)
	for name, c := range map[string]struct {
		text          string // with an "@" where the anchor stands
		written       string // what may be said without the anchor, and not with it
		pointer, with string
		message       string
	}{
		"an unknown key": {"resources: { db: { type: kv, @extra : 1 } }", "extra", "/resources/db/extra", "/resources/db",
			`unknown key in the resource "db"`},
		"the name above one": {"resources: { @records : { type: kv, extra: 1 } }", "records", "/resources/records/extra", "/resources",
			`unknown key "extra" in a resource`},
		"a name": {"entries: { @Orders : {} }", "orders", "/entries/Orders", "/entries",
			"this key cannot be the name of an entry: "},
		"a name that is too long": {"entries: { @" + long + " : {} }", long, "/entries/" + long, "/entries",
			"this key cannot be the name of an entry: it has too many characters: at most "},
		"a value of the wrong form": {"default_target: @Orders", "orders", "/default_target", "/default_target",
			`"default_target" does not take the value it has: `},
		"a number for a text": {"default_target: @4711", "4711", "/default_target", "/default_target",
			`"default_target" must be a name, not a number`},
		"a text for a number": {`entries: { api: { triggers: [ { http: { port: @"4711" } } ] } }`, "4711", "/entries/api/triggers/0/http/port", "/entries/api/triggers/0/http/port",
			`"http.port" of trigger 1 of the entry "api" must be a whole number from 1 to 65535, not a text`},
		"a number out of range": {"entries: { @orders : { triggers: [ { http: { port: 70000 } } ] } }", "orders", "/entries/orders/triggers/0/http/port", "/entries",
			`"http.port" of trigger 1 of an entry `},
		"a text for a list": {"entries: { api: { uses: @orders } }", "orders", "/entries/api/uses", "/entries/api/uses",
			`"uses" of the entry "api" must be a list`},
	} {
		text := complete(c.text)
		d, plain := loadText(stated + strings.Replace(text, "@", "", 1))
		shared, ds := loadText(stated + strings.Replace(text, "@", "&here ", 1))
		if d != nil || shared != nil || len(plain) != 1 || len(ds) != 1 || plain[0].Code != ds[0].Code {
			t.Errorf("%s: without the anchor\n%+v\nand with it\n%+v", name, plain, ds)
			continue
		}
		if plain[0].Pointer != c.pointer || !strings.Contains(said(plain[0]), c.written) {
			t.Errorf("%s: without the anchor, %+v", name, plain[0])
		}
		if ds[0].Pointer != c.with || !strings.HasPrefix(ds[0].Message, c.message) || strings.Contains(said(ds[0]), c.written) {
			t.Errorf("%s: %+v, want the pointer %q and %q", name, ds[0], c.with, c.message)
		}
		if _, ds := loadText(strings.Replace(text, "@", "&here ", 1)); slices.ContainsFunc(ds, func(f caravan.Diagnostic) bool { return strings.Contains(said(f), c.written) }) {
			t.Errorf("%s, without a version: %+v", name, ds)
		}
	}
}

// words are the texts that an author chose in a file, each with whether it is a key, and
// whether one of its places is a key of the root or a place below a secret.
type words map[string]*struct{ key, root, secret bool }

func wordsOf(tree any) words {
	out := words{}
	add := func(word string, at []string, key bool) {
		if word == "" {
			return
		}
		if out[word] == nil {
			out[word] = &struct{ key, root, secret bool }{}
		}
		out[word].key = out[word].key || key
		out[word].root = out[word].root || key && len(at) == 1
		out[word].secret = out[word].secret || at[0] == "secrets" && len(at) > 2
	}
	walkTree(tree, nil, func(at []string, key string, scalar any) {
		if scalar == nil {
			if !display.Changed().Key("/" + strings.Join(at, "/")).Shown() {
				add(key, at, true)
			}
			return
		}
		add(fmt.Sprint(scalar), at, false)
	})
	return out
}

// walkTree calls visit with each key of a tree and no scalar, and with each text and number.
func walkTree(tree any, at []string, visit func(at []string, key string, scalar any)) {
	switch v := tree.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			inside := append(slices.Clone(at), strings.NewReplacer("~", "~0", "/", "~1").Replace(key))
			visit(inside, key, nil)
			walkTree(v[key], inside, visit)
		}
	case []any:
		for i, item := range v {
			walkTree(item, append(slices.Clone(at), fmt.Sprint(i)), visit)
		}
	case string, json.Number:
		visit(at, "", v)
	}
}

// inPlaceOf returns a tree with one word for another wherever an author chose it.
func inPlaceOf(tree any, at []string, word, instead string) any {
	switch v := tree.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, value := range v {
			inside := append(slices.Clone(at), strings.NewReplacer("~", "~0", "/", "~1").Replace(key))
			value = inPlaceOf(value, inside, word, instead)
			if key == word && !display.Changed().Key("/"+strings.Join(inside, "/")).Shown() {
				key = instead
			}
			out[key] = value
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = inPlaceOf(item, append(slices.Clone(at), fmt.Sprint(i)), word, instead)
		}
		return out
	case string:
		if v == word {
			return instead
		}
	case json.Number:
		if v.String() == word && strings.Trim(instead, "0123456789") == "" {
			return json.Number(instead)
		}
	}
	return tree
}

// asText writes each member of the root on a line of its own, its value by form.
func asText(t *testing.T, tree any, form func(value string) string) string {
	t.Helper()
	text := ""
	root := tree.(map[string]any)
	for _, key := range slices.Sorted(maps.Keys(root)) {
		value, err := json.Marshal(root[key])
		if err != nil {
			t.Fatal(err)
		}
		text += fmt.Sprintf("%q: %s\n", key, form(string(value)))
	}
	return text
}

// TestLoadShowsNothingOfFormerFiles puts a marker in place of each text and number that an
// author chose in the files of the old format, where the same is then found in the file. Each
// is written as it is, where no value is said and no key below a secret; and with an anchor
// on, and with a merge key in, every member of the root, where nothing below it is said. With
// its version stated, a file of the first form may show a value at an ordinary place.
func TestLoadShowsNothingOfFormerFiles(t *testing.T) {
	markers, cases, findings, plainly := 0, 0, 0, 0
	for _, name := range formerFixtures(t) {
		data, err := os.ReadFile(name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		read, found := load.Read("f", data)
		if len(found) > 0 {
			t.Fatalf("%s: %+v", name, found)
		}
		asItIs := func(value string) string { return value }
		codesIn := func(tree any) []string {
			_, ds := loadText(asText(t, tree, asItIs))
			return slices.Sorted(slices.Values(codes(ds)))
		}
		tree := read.Tree
		want := codesIn(tree)
		all, closed, marks := map[string]bool{}, map[string]bool{}, 0
		author := wordsOf(tree)
		for _, word := range slices.Sorted(maps.Keys(author)) {
			marks++
			letters := "zq" + string([]rune{rune('a' + marks/26), rune('a' + marks%26)}) + "k"
			number := fmt.Sprint(907_000_000 + marks)
			large := strings.ToUpper(letters)
			for _, instead := range []string{word + letters, letters, large, word + "_" + large, word + "/" + letters, "/" + letters, number} {
				marked := inPlaceOf(tree, nil, word, instead)
				if !slices.Equal(codesIn(marked), want) || len(wordsOf(marked)) != len(author) || wordsOf(marked)[instead] == nil {
					continue
				}
				tree, markers = marked, markers+1
				marker := letters
				if instead == number {
					marker = number
				}
				a := author[word]
				if !a.root {
					all[marker] = true
				}
				if !a.key || a.secret {
					closed[marker] = true
				}
				break
			}
		}
		i := 0
		for form, write := range map[string]func(string) string{
			"as it is": asItIs,
			"anchored": func(value string) string { i++; return fmt.Sprintf("&s%d %s", i, value) },
			"merged": func(value string) string {
				if value[0] == '{' && value != "{}" {
					return "{<<: " + value + "}"
				}
				i++
				return fmt.Sprintf("&s%d %s", i, value)
			},
		} {
			never := all
			if form == "as it is" {
				never = closed
			}
			text := asText(t, tree, write)
			d, ds := loadText(text)
			if got := slices.Sorted(slices.Values(codes(ds))); d != nil || !slices.Equal(got, want) {
				t.Errorf("%s, %s: codes %q, want %q", name, form, got, want)
			}
			if form != "as it is" {
				// The file with its version, whose hints come from the rows of the old format.
				_, with := loadText(stated + text)
				ds = append(ds, with...)
			}
			cases++
			findings += len(ds)
			shows := false
			for _, f := range ds {
				for marker := range all {
					in := strings.Contains(said(f), marker)
					shows = shows || in
					if in && never[marker] {
						t.Errorf("%s, %s: %q is said in\n%+v\nof\n%s", name, form, marker, f, text)
					}
				}
			}
			if shows {
				plainly++
			}
		}
	}
	t.Logf("%d markers in %d cases with %d diagnostics; %d cases show a name", markers, cases, findings, plainly)
	if markers < 600 || cases < 3*216 || findings < 1500 || plainly < 100 {
		t.Error("too few for a test")
	}
}
