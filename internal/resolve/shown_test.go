package resolve

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/load"
)

// The tests here put a marker into each text that an author chose, and look for the
// markers in what the rules say. A marker is found again in any letter case and with
// any separators put into it.

// markerOf returns the letters of marker n. They are no part of a word that Caravan
// says, or of another marker.
func markerOf(n int) string {
	return "zq" + string([]rune{rune('a' + n/676%26), rune('a' + n/26%26), rune('a' + n%26)}) + "k"
}

// candidates are texts with a marker that can stand for a text. The first keep its
// order among others.
func candidates(s string, n int) []string {
	small := markerOf(n)
	large := strings.ToUpper(small[:1]) + small[1:]
	return []string{s + small, s + large, small, large, s + "-" + small, s + "/" + small, small + "/" + s, small + s}
}

var separators = regexp.MustCompile(`[^\pL\pN]+`)

func squeezed(s string) string { return strings.ToLower(separators.ReplaceAllString(s, "")) }

func leaked(d diag.Diagnostic, markers []int) []string {
	var out []string
	said := squeezed(d.Message) + "\n" + squeezed(d.Hint) + "\n" + squeezed(d.Pointer)
	for _, n := range markers {
		if m := markerOf(n); strings.Contains(said, m) {
			out = append(out, m)
		}
	}
	return out
}

// servicesKey is the key of the services in a compose file, in each of its forms.
var servicesKey = regexp.MustCompile(`(?m)^services:|"services":`)

// marked is a case whose texts are being given their markers.
type marked struct {
	name    string
	tree    any
	compose string
	shares  bool         // the services have an anchor, so that no name of one is its own text
	files   fstest.MapFS // nil for no source tree
	made    []string     // what the case was made to find, see madeFor

	words          map[string]int // the marker of each word, by the word as it is now
	closed, shared []int          // the markers of what stands below a secret, and of all else
	unmarked       []string       // the words whose finding would be another with any marker
}

func (m *marked) inputs() Inputs {
	var in Inputs
	if m.compose != "" {
		text := m.compose
		if m.shares {
			text = servicesKey.ReplaceAllString(text, "${0} &services")
		}
		in.Compose = &ComposeFile{Name: "compose.yaml", Data: []byte(text)}
	}
	if m.files != nil {
		in.Source = m.files
	}
	return in
}

func (m *marked) check(name string, text string) (*definition.Definition, Result, diag.Diagnostics) {
	got, found := load.Definition(name, []byte(text))
	if got.Definition == nil {
		return nil, Result{}, found
	}
	return got.Definition, Check(got.Definition, m.inputs(), EveryTarget()), nil
}

// madeFor writes which rules the findings came from and what each is about. The
// words are those of the case before it was marked.
func madeFor(found []Finding, before map[string]string) []string {
	was := func(s string) string {
		for _, now := range slices.Sorted(maps.Keys(before)) {
			s = strings.ReplaceAll(s, escape.Replace(now), escape.Replace(before[now]))
		}
		return s
	}
	var out []string
	for _, f := range found {
		if f.Subject.Kind == OfCompose {
			out = append(out, f.Code.String()) // it stands in the other file
			continue
		}
		out = append(out, fmt.Sprint(f.Code, " ", was(f.Pointer), " ", f.OnKey, " ", was(f.Target), " ", f.Subject.Kind, " ", was(f.Subject.ID)))
	}
	slices.Sort(out)
	return out
}

// authorWords returns the texts of a tree that an author chose, by whether they stand
// below a secret. The version is not one, and nor is a value of a fixed list, which
// the schema refuses in any other form.
func authorWords(tree any) (ordinary, secret []string) {
	add := func(s string, at []string) {
		to := &ordinary
		if len(at) > 2 && at[0] == "secrets" {
			to = &secret
		}
		if s != "" && !slices.Contains(*to, s) {
			*to = append(*to, s)
		}
	}
	var walk func(v any, at []string)
	walk = func(v any, at []string) {
		switch v := v.(type) {
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				inside := append(slices.Clone(at), key)
				if !display.Changed().Key("/" + strings.Join(mapped(inside, escape.Replace), "/")).Shown() {
					add(key, inside)
				}
				walk(v[key], inside)
			}
		case []any:
			for i, item := range v {
				walk(item, append(slices.Clone(at), fmt.Sprint(i)))
			}
		case string:
			if !slices.Equal(at, []string{"caravan"}) {
				add(v, at)
			}
		}
	}
	walk(tree, nil)
	return ordinary, secret
}

func mapped(items []string, f func(string) string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = f(s)
	}
	return out
}

// replaced returns a tree with one word in place of another, wherever it is an
// author's own on one side of the secrets.
func replaced(tree any, word, instead string, secret bool) any {
	var walk func(v any, at []string) any
	here := func(at []string) bool { return (len(at) > 2 && at[0] == "secrets") == secret }
	walk = func(v any, at []string) any {
		switch v := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for key, x := range v {
				inside := append(slices.Clone(at), key)
				x = walk(x, inside)
				if key == word && here(inside) && !display.Changed().Key("/"+strings.Join(mapped(inside, escape.Replace), "/")).Shown() {
					key = instead
				}
				out[key] = x
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, x := range v {
				out[i] = walk(x, append(slices.Clone(at), fmt.Sprint(i)))
			}
			return out
		case string:
			if v == word && here(at) && !slices.Equal(at, []string{"caravan"}) {
				return instead
			}
		}
		return v
	}
	return walk(tree, nil)
}

// inCompose replaces a whole word of a compose file, so that the services keep the
// ids of the entries.
func inCompose(text, word, instead string) string {
	return regexp.MustCompile(`(^|[^\pL\pN_.-])`+regexp.QuoteMeta(word)+`("?\s*[:}\]\n,])`).ReplaceAllString(text, "${1}"+strings.ReplaceAll(instead, "$", "$$")+"${2}")
}

func inFiles(files fstest.MapFS, word, instead string) fstest.MapFS {
	if files == nil {
		return nil
	}
	out := fstest.MapFS{}
	for name, f := range files {
		if name == word || strings.HasPrefix(name, word+"/") {
			name = instead + name[len(word):]
		}
		out[name] = f
	}
	return out
}

// mark gives each text a marker, where the rules then still find the same.
func mark(t *testing.T, c inputCase) *marked {
	t.Helper()
	d := loaded(t, c.text)
	m := &marked{name: c.name, tree: treeOf(d), compose: c.compose, words: map[string]int{}}
	switch source := c.inputs().Source.(type) {
	case nil:
	case fstest.MapFS:
		m.files = source
	default:
		m.files = held(t, source)
	}
	before := map[string]string{}
	_, first, _ := m.check("caravan.json", inJSON(m.tree))
	m.made = madeFor(first.Findings, nil)
	if len(m.made) == 0 {
		return m
	}
	n := 0
	give := func(words []string, secret bool) {
		for _, word := range words {
			n++
			had := len(m.closed) + len(m.shared)
			for _, instead := range candidates(word, n) {
				next := *m
				next.tree = replaced(m.tree, word, instead, secret)
				if !secret {
					next.compose, next.files = inCompose(m.compose, word, instead), inFiles(m.files, word, instead)
				}
				_, r, refused := next.check("caravan.json", inJSON(next.tree))
				was := maps.Clone(before)
				was[instead] = word
				if refused != nil || !slices.Equal(madeFor(r.Findings, was), m.made) {
					continue
				}
				m.tree, m.compose, m.files, before = next.tree, next.compose, next.files, was
				if secret {
					m.closed = append(m.closed, n)
				} else {
					m.shared = append(m.shared, n)
					m.words[instead] = n
				}
				break
			}
			if len(m.closed)+len(m.shared) == had {
				m.unmarked = append(m.unmarked, word)
			}
		}
	}
	ordinary, secret := authorWords(m.tree)
	give(ordinary, false)
	give(secret, true)
	// From here on a case is held to the findings it has with its markers.
	_, r, _ := m.check("caravan.json", inJSON(m.tree))
	m.made = madeFor(r.Findings, nil)
	return m
}

// held copies a tree, so that its directories can get other names.
func held(t *testing.T, source fs.FS) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	err := fs.WalkDir(source, ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[name] = &fstest.MapFile{Mode: d.Type()}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func inJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// written writes a tree as YAML, with each member of the root on a line of its own,
// the version and the name first. The value of a member goes through byHand. Every
// text that is the word aliased is written as the alias *k, but for the name.
func written(tree any, byHand func(key, value string) string, aliased string) string {
	scalar := func(v any) string {
		if s, ok := v.(string); ok && s == aliased && aliased != "" {
			return "*k "
		}
		return inJSON(v)
	}
	var write func(v any) string
	write = func(v any) string {
		switch v := v.(type) {
		case map[string]any:
			var members []string
			for _, key := range slices.Sorted(maps.Keys(v)) {
				members = append(members, scalar(key)+": "+write(v[key]))
			}
			return "{" + strings.Join(members, ", ") + "}"
		case []any:
			var items []string
			for _, item := range v {
				items = append(items, write(item))
			}
			return "[" + strings.Join(items, ", ") + "]"
		}
		return scalar(v)
	}
	root := tree.(map[string]any)
	order := slices.DeleteFunc(slices.Sorted(maps.Keys(root)), func(s string) bool { return s == "caravan" || s == "name" })
	var b strings.Builder
	fmt.Fprintf(&b, "caravan: %s\n", inJSON(root["caravan"]))
	if aliased != "" {
		fmt.Fprintf(&b, "name: &k %s\n", inJSON(aliased))
	} else {
		fmt.Fprintf(&b, "name: %s\n", byHand("name", inJSON(root["name"])))
	}
	for _, key := range order {
		fmt.Fprintf(&b, "%q: %s\n", key, byHand(key, write(root[key])))
	}
	return b.String()
}

func asItIs(_, value string) string { return value }

// anchored gives each member of the root an anchor, so that all text in it could be
// read in another place as well.
func anchored(key, value string) string { return "&s_" + key + " " + value }

// merged has a merge key bring the members of each map below the root.
func merged(key, value string) string {
	if value[0] == '{' && value != "{}" {
		return "{<<: " + value + "}"
	}
	return anchored(key, value)
}

// namable are words that can be the name of the definition, which has the anchor.
var namable = regexp.MustCompile(`^[a-z][a-z0-9-]{0,38}[a-z0-9]$`)

// TestWhatRulesShow marks every fixture and every case that has a finding of a rule.
// It is written as it is, where what stands below a secret is not said; with an anchor
// on, and with a merge key in, every member of the root; and with every place of one
// word as an alias. Then nothing of the text is said. The same holds for a definition
// changed in Go. In one built in Go the place alone decides, so that what stands below
// a secret is not said and the rest is: that is the control.
func TestWhatRulesShow(t *testing.T) {
	cases, markers, closed, told, rules := 0, 0, 0, 0, map[string]bool{}
	unmarked := map[string]int{}
	seen := map[string]bool{}
	for _, c := range slices.Concat(allCases(t), corpusCases(t)) {
		if seen[c.text+c.compose] && c.source != nil {
			continue
		}
		m := mark(t, c)
		if len(m.made) == 0 {
			continue
		}
		seen[c.text+c.compose] = true
		markers, closed = markers+len(m.shared)+len(m.closed), closed+len(m.closed)
		for _, word := range m.unmarked {
			unmarked[word]++
		}
		silent := func(form string, r Result, not []int) {
			t.Helper()
			cases++
			if made := madeFor(r.Findings, nil); !slices.Equal(made, m.made) {
				t.Errorf("%s, %s: made for\n%q\nand found\n%q", m.name, form, m.made, made)
			}
			for _, f := range r.Findings {
				rules[f.Code.String()] = true
				d := f.Diagnostic

				if found := leaked(d, not); len(found) > 0 {
					t.Errorf("%s, %s: %q is shown in %s\npointer %s", m.name, form, found, f.Diagnostic.Text(), d.Pointer)
				}
			}
		}
		holds := func(form, text string, not []int) (*definition.Definition, Result) {
			t.Helper()
			d, r, refused := m.check("caravan.yaml", text)
			if refused != nil {
				t.Fatalf("%s, %s: %s\n%s", m.name, form, refused.Text(), text)
			}
			silent(form, r, not)
			return d, r
		}
		everything := slices.Concat(m.shared, m.closed)
		m.shares = false
		d, plain := holds("as it is", written(m.tree, asItIs, ""), m.closed)
		m.shares = true
		for form, byHand := range map[string]func(string, string) string{"anchored": anchored, "merged": merged} {
			_, r := holds(form, written(m.tree, byHand, ""), everything)
			permittedDifferences(t, m.name+", "+form, plain, r)
		}
		for word, n := range m.words {
			if namable.MatchString(word) {
				holds("with aliases for "+word, written(m.tree, asItIs, word), []int{n})
			}
		}

		m.shares = false
		silent("built", Check(builtFrom(d), m.inputs(), EveryTarget()), m.closed)
		for _, f := range Check(builtFrom(d), m.inputs(), EveryTarget()).Findings {
			if len(leaked(f.Diagnostic, m.shared)) > 0 {
				told++
				break
			}
		}
		if d.OutputDir == nil {
			d.OutputDir = new("changed")
		} else {
			d.OutputDir = nil
		}
		m.shares = true
		silent("changed", Check(d, m.inputs(), EveryTarget()), everything)
	}
	t.Logf("%d markers, %d of them below a secret, in %d cases for %d rules; %d definitions show a marker where all text is their own",
		markers, closed, cases, len(rules), told)
	t.Logf("without a marker, since the finding would be another: %v", unmarked)
	if markers < 500 || closed < 3 || cases < 800 || len(rules) < 28 || told < 80 {
		t.Error("too few for a test")
	}
}

// permittedDifferences compares the findings of one definition in two texts, the
// second of which has shared text. The rules and what they are about are the same. The
// pointer of the second may be a part of that of the first, and its hint and message
// may say less.
func permittedDifferences(t *testing.T, name string, plain, shared Result) {
	t.Helper()
	if len(plain.Findings) != len(shared.Findings) {
		t.Errorf("%s: %d findings, and %d", name, len(plain.Findings), len(shared.Findings))
		return
	}
	for i, f := range shared.Findings {
		p := plain.Findings[i]
		// The reader of the compose file gives only what may be shown of a pointer.
		if f.Code != p.Code || f.Pointer != p.Pointer && f.Subject.Kind != OfCompose || f.Subject != p.Subject || f.Target != p.Target || f.OnKey != p.OnKey {
			t.Errorf("%s: another finding: %+v, and %+v", name, p, f)
		}
		rest, ok := strings.CutPrefix(p.Diagnostic.Pointer, f.Diagnostic.Pointer)
		if !ok || rest != "" && rest[0] != '/' {
			t.Errorf("%s: at %q, and at %q", name, p.Diagnostic.Pointer, f.Diagnostic.Pointer)
		}
		if len(f.Fixes) > len(p.Fixes) || f.Diagnostic.Severity != p.Diagnostic.Severity {
			t.Errorf("%s: %+v, and %+v", name, p.Diagnostic, f.Diagnostic)
		}
	}
}

// TestSharedTwin has one case of shared text beside its twin in JSON, and says what
// each shows.
func TestSharedTwin(t *testing.T) {
	yaml := loaded(t, head+"entries: {a: {uses: &u [{resource: q, access: read}]}, b: {uses: *u}}\nresources: {q: {type: queue}}\n"+local)
	twin, found := load.Definition("caravan.json", asJSON(t, treeOf(yaml)))
	if twin.Definition == nil {
		t.Fatal(found.Text())
	}
	refused := []string{"target.access-level /entries/a/uses/0/access@local", "target.access-level /entries/b/uses/0/access@local"}
	one, other := every(t, twin.Definition), every(t, yaml)
	permittedDifferences(t, "a shared list", one, other)
	one, other = whatElse(t, one, refused...), whatElse(t, other, refused...)
	if len(other.Findings) != 2 {
		t.Fatalf("got %s", other.Diagnostics.Text())
	}
	for i := range other.Findings {
		a, b := one.Findings[i].Diagnostic, other.Findings[i].Diagnostic
		if !strings.Contains(a.Message, `"read"`) || !strings.HasPrefix(a.Hint, "name it alone, with no access") || strings.Contains(b.Message, "read") || strings.HasPrefix(b.Hint, "name it alone") {
			t.Errorf("as JSON %s\nas YAML %s", a.Text(), b.Text())
		}
	}
}

// TestWithheldByRules has the cases that are easy to get wrong, each with the whole of
// what is said.
func TestWithheldByRules(t *testing.T) {
	const target = "targets: {local: {runtime: docker-compose}}\n"
	cron := func(zone, rest string) string {
		return head + rest + "entries: {a: {triggers: [{cron: {schedule: '0 9 * * 1', path: /t, timezone: " + zone + "}}]}}\n" + target
	}
	for _, c := range []struct{ name, text, pointer, message, hint string }{
		{"the id of a secret is said, and what is below it is not",
			head + "entries: {a: {}}\nsecrets: {stripe: {from: env, id: hunter-two}}\n" + target,
			"/secrets/stripe/id", `the secret "stripe" does not come from a store, so its "id" cannot act`,
			`remove "id"; to read the secret from a store is not supported yet`},
		{"an id of a secret that an alias writes",
			"caravan: \"0.1\"\nname: &n hunter-two\nentries: {a: {}}\nsecrets: {*n : {from: env, id: x}}\n" + target,
			"/secrets", `a secret does not come from a store, so its "id" cannot act`,
			`remove "id"; to read the secret from a store is not supported yet`},
		{"an ordinary field",
			cron("europe/paris", ""), "/entries/a/triggers/0/cron/timezone",
			`trigger 1 of the entry "a" has the time zone "europe/paris", which is not a known one`, `write "Europe/Paris"`},
		{"a field that an alias writes, with a spelling that would tell it",
			cron("*z", "output_dir: &z europe/paris\n"), "/entries/a/triggers/0/cron/timezone",
			`trigger 1 of the entry "a" has a time zone, which is not a known one`,
			`a time zone is a name of the IANA database, in the letter case it has there; ` + display.EditReachesFurther},
		{"a member that a merge brings",
			head + "entries: {a: {}}\nresources: {q: {<<: {database: hunter}, type: queue}}\n" + target,
			"/resources/q/database", `the resource "q" has "database", which a resource of the type "queue" does not have`,
			`"database" is a key of a resource of the type "db.sql"; ` + display.EditReachesFurther},
		{"an entry below a map with an anchor",
			head + "entries: &e {hunter: {uses: [two]}}\n" + target,
			"/entries", `an entry uses a name, which is neither a resource nor a secret`,
			`an item of "uses" names a resource or a secret; ` + display.EditReachesFurther},
		{"an entry with an alias below it keeps its name",
			head + "output_dir: &o two\nentries: {a: {uses: [*o ]}}\n" + target,
			"/entries/a/uses/0", `the entry "a" uses a name, which is neither a resource nor a secret`,
			`an item of "uses" names a resource or a secret; ` + display.EditReachesFurther},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := every(t, loaded(t, c.text))
			if strings.Contains(c.text, "cron:") {
				r = whatElse(t, r, "target.cron /entries/a/triggers/0/cron@local")
			}
			if len(r.Diagnostics) != 1 {
				t.Fatalf("got %s", r.Diagnostics.Text())
			}
			if d := r.Diagnostics[0]; d.Pointer != c.pointer || d.Message != c.message || d.Hint != c.hint {
				t.Errorf("got  %s\n%s\n%s\nwant %s\n%s\n%s", d.Pointer, d.Message, d.Hint, c.pointer, c.message, c.hint)
			}
		})
	}
}
