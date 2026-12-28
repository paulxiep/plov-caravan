package load

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// sharedStart has a misspelled value of its own, away from everything shared.
const sharedStart = `caravan: "0.1"
name: shop
targets: { local: { runtime: docker-compos } }
`

var typo = finding{"definition.invalid-value", "/targets/local/runtime", 3, 21,
	`"runtime" of the target "local" cannot be "docker-compos": it takes "docker-compose" or "aws"`,
	`did you mean "docker-compose"?`}

const (
	noEntries    = "entries: { api: {} }\n"
	resourceKeys = `the keys here are "composition", "database", "extensions", "max_message_bytes", "public_read", ` +
		`"retention", "settings", "size_gib", "type", "variant" and "version"`
	secretKeys = `the keys here are "from", "id" and "name"`
	nameRule   = `a name here is a lowercase letter, then lowercase letters, digits, "_" or "-"`
	unitRule   = "a duration is a whole number above 0 and one of the units s, m, h and d"
)

// sharedTexts are definitions in which one text is read at several places, and is
// wrong at one of them at least. An edit that mends one place would spoil another,
// or only move the fault.
//
// written is the same definition with every value written out where it stands.
// found leaves out the fixed sentence at the end of each hint.
var sharedTexts = []struct {
	name, text, written string
	found               []finding
}{
	{"a path used as a port",
		sharedStart + `entries: { api: { path: &x "8080", triggers: [{ http: { port: *x } }] } }`,
		sharedStart + `entries: { api: { path: "8080", triggers: [{ http: { port: "8080" } }] } }`,
		[]finding{
			typo,
			{"definition.wrong-type", "/entries/api/triggers/0/http/port", 4, 25,
				`"http.port" of trigger 1 of the entry "api" must be a whole number from 1 to 65535, not a text`,
				"this place takes a whole number from 1 to 65535"},
		}},
	{"a duration used as a number",
		sharedStart + noEntries + `resources: { jobs: { type: queue, retention: &d 4d, max_message_bytes: *d } }`,
		sharedStart + noEntries + `resources: { jobs: { type: queue, retention: 4d, max_message_bytes: 4d } }`,
		[]finding{
			typo,
			{"definition.wrong-type", "/resources/jobs/max_message_bytes", 5, 46,
				`"max_message_bytes" of the resource "jobs" must be a whole number from 1 to 2147483647, not a text`,
				"this place takes a whole number from 1 to 2147483647"},
		}},
	{"a key that is a name in one map and none in the other",
		sharedStart + "entries: &m { Api: lambda }\nseams: *m",
		sharedStart + "entries: { Api: lambda }\nseams: { Api: lambda }",
		entriesAsSeams},
	{"such a key in a merged map",
		sharedStart + "entries: &m { Api: lambda }\nseams: { <<: *m }",
		sharedStart + "entries: { Api: lambda }\nseams: { Api: lambda }",
		entriesAsSeams},
	{"a backend used as the wagons",
		`caravan: "0.1"
name: shop
targets: { local: { runtime: docker-compos }, other: { runtime: aws, backend: &m { Bucket: 3, lock_table: t } } }
` + noEntries + "seams: *m",
		`caravan: "0.1"
name: shop
targets: { local: { runtime: docker-compos }, other: { runtime: aws, backend: { Bucket: 3, lock_table: t } } }
` + noEntries + "seams: { Bucket: 3, lock_table: t }",
		[]finding{
			typo,
			{"definition.unknown-key", "/targets/other/backend", 3, 84, `unknown key in "backend" of the target "other"`,
				`the keys here are "bucket", "key", "lock_table" and "region"; "bucket" is required and missing`},
			{"definition.wrong-type", "/seams", 3, 84, `a wagon must be a map, not a number`, "this place takes a map"},
			{"definition.invalid-name", "/seams", 3, 95,
				`this key cannot be the name of a wagon: a wagon's name is a capital letter, then letters or digits`,
				"a wagon's name is a capital letter, then letters or digits"},
		}},
	{"an unknown key that holds the anchor of another key",
		sharedStart + noEntries + `resources:
  jobs: { type: queue, extra: { &k retention: 4d } }
  mail: { type: queue, *k : 7d }`,
		sharedStart + noEntries + `resources:
  jobs: { type: queue, extra: { retention: 4d } }
  mail: { type: queue, retention: 7d }`,
		[]finding{
			typo,
			{"definition.unknown-key", "/resources/jobs/extra", 6, 24, `unknown key "extra" in the resource "jobs"`, resourceKeys},
		}},
	{"one map as a target and as a secret",
		`caravan: "0.1"
name: shop
targets: { local: { runtime: docker-compos }, other: &m { runtme: aws } }
` + noEntries + "secrets: { key: *m }",
		`caravan: "0.1"
name: shop
targets: { local: { runtime: docker-compos }, other: { runtme: aws } }
` + noEntries + "secrets: { key: { runtme: aws } }",
		[]finding{
			typo,
			{"definition.unknown-key", "/secrets/key", 3, 59, `unknown key in the secret "key"`, secretKeys},
			{"definition.unknown-key", "/targets/other", 3, 59, `unknown key in the target "other"`,
				`the keys here are "backend", "composition", "creds_passthrough", "default_composition", "entries", "region", "runtime" and "seams"; "runtime" is required and missing`},
		}},
	{"an alias in a merged member that loses",
		sharedStart + noEntries + `resources:
  jobs: { type: queue, retention: &d 4 days }
  mail: { <<: { retention: *d }, type: queue, retention: 7d }`,
		sharedStart + noEntries + `resources:
  jobs: { type: queue, retention: 4 days }
  mail: { type: queue, retention: 7d }`,
		[]finding{
			typo,
			{"definition.invalid-value", "/resources/jobs/retention", 6, 24,
				`"retention" of the resource "jobs" does not take the value it has: ` + unitRule, unitRule},
		}},
	{"a wrong value that holds the anchor of a right one",
		sharedStart + "entries: { api: { singleton: { a: &p ./api }, path: *p } }",
		sharedStart + "entries: { api: { singleton: { a: ./api }, path: ./api } }",
		[]finding{
			typo,
			{"definition.wrong-type", "/entries/api/singleton", 4, 19, `"singleton" of the entry "api" must be true or false, not a map`,
				"the values here are true and false"},
		}},
	{"a trigger with two keys in a list read twice",
		sharedStart + `entries:
  api: { triggers: &t [{ http: { port: 80 }, cron: { schedule: "0 5 * * *" } }] }
  web: { triggers: *t }`,
		sharedStart + `entries:
  api: { triggers: [{ http: { port: 80 }, cron: { schedule: "0 5 * * *" } }] }
  web: { triggers: [{ http: { port: 80 }, cron: { schedule: "0 5 * * *" } }] }`,
		[]finding{
			typo,
			{"definition.invalid-value", "/entries/api/triggers/0", 5, 24,
				`trigger 1 of the entry "api" has the keys "cron" and "http": it takes only one`, `exactly one of "cron", "http" and "queue" can be here`},
			{"definition.invalid-value", "/entries/web/triggers/0", 5, 24,
				`trigger 1 of the entry "web" has the keys "cron" and "http": it takes only one`, `exactly one of "cron", "http" and "queue" can be here`},
		}},
	// Another name for the key could cover a merged member. Its value is plain.
	{"a misspelled key beside a merge key",
		sharedStart + noEntries + "resources: { jobs: { <<: { type: queue }, retension: 4d } }",
		sharedStart + noEntries + "resources: { jobs: { type: queue, retension: 4d } }",
		[]finding{
			typo,
			{"definition.unknown-key", "/resources/jobs/retension", 5, 43, `unknown key "retension" in the resource "jobs"`, resourceKeys},
		}},
	// Two findings at one place are in the order of their messages, and not in that of
	// their pointers.
	{"a wagon used as a secret",
		sharedStart + noEntries + "seams: { Billing: &m { provider: api, callers: [api], extra: 1 } }\nsecrets: { key: *m }",
		sharedStart + noEntries + "seams: { Billing: { provider: api, callers: [api], extra: 1 } }\nsecrets: { key: { provider: api, callers: [api], extra: 1 } }",
		[]finding{
			typo,
			{"definition.unknown-key", "/secrets/key", 5, 24, `unknown key in the secret "key"`, secretKeys},
			{"definition.unknown-key", "/secrets/key", 5, 39, `unknown key in the secret "key"`, secretKeys},
			{"definition.unknown-key", "/secrets/key", 5, 55, `unknown key in the secret "key"`, secretKeys},
			{"definition.unknown-key", "/seams/Billing", 5, 55, `unknown key in the wagon "Billing"`,
				`the keys here are "callers", "function_stage", "interface", "provider" and "service_name"`},
		}},
	// The reader refuses these two, and the schema never sees them.
	{"a version used as a port",
		"caravan: &v 16\nname: shop\nentries: { api: { triggers: [{ http: { port: *v } }] } }",
		"caravan: 16\nname: shop\nentries: { api: { triggers: [{ http: { port: 16 } }] } }",
		[]finding{
			{"definition.version-not-string", "/caravan", 1, 1, "the version is not a string", `the version is a string, and the one this Caravan reads is "0.1"`},
		}},
	{"a key used as a port",
		sharedStart + "entries: { &p 80: {}, api: { triggers: [{ http: { port: *p } }] } }",
		sharedStart + "entries: { 80: {}, api: { triggers: [{ http: { port: 80 } }] } }",
		[]finding{
			{"definition.key-not-string", "/entries", 4, 12, "the key here is not a string", "a key is a string"},
		}},
}

var entriesAsSeams = []finding{
	typo,
	{"definition.invalid-name", "/entries", 4, 15, `this key cannot be the name of an entry: ` + nameRule, nameRule + ", with at most 63 characters"},
	{"definition.wrong-type", "/seams", 4, 15, `a wagon must be a map, not a text`, "this place takes a map"},
}

// advises matches what tells an edit, or guesses at what was meant.
// The words of the format, which are in quotes, are not looked at.
var advises = regexp.MustCompile(`did you mean|closest|such as|of that form|\b(?:write|add|remove|put|give|shorten|choose|rename)\b`)

var quoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// withheld says of a hint whether advice was withheld in it, and returns what it
// says of the place. It fails a test when that is advice.
func withheld(t *testing.T, hint string) (rule string, ok bool) {
	t.Helper()
	rule, ok = strings.CutSuffix(hint, "; "+display.EditReachesFurther)
	if ok && (rule == "" || advises.MatchString(quoted.ReplaceAllString(rule, ""))) {
		t.Errorf("advice was withheld, and the hint is %q", hint)
	}
	return rule, ok
}

// TestSharedText: where an edit would change more than the place at fault, the hint
// is a rule of the format with the reason, and the findings are otherwise those of
// the same value written out, as YAML or as JSON. A fault elsewhere keeps its fix.
func TestSharedText(t *testing.T) {
	for _, c := range sharedTexts {
		t.Run(c.name, func(t *testing.T) {
			want := slices.Clone(c.found)
			for i := range want {
				if want[i] != typo {
					want[i].Hint += "; " + display.EditReachesFurther
				}
			}
			shared, found := Read("", []byte(c.text))
			_, foundLoading := Definition("", []byte(c.text))
			if got := findings(foundLoading); !slices.Equal(got, want) {
				t.Errorf("findings\n%+v\nwant\n%+v", got, want)
			}
			for _, d := range foundLoading {
				if _, ok := withheld(t, d.Hint); ok != (d.Pointer != typo.Pointer) {
					t.Errorf("%s: whether advice was withheld: %v", d.Pointer, ok)
				}
			}

			written, _ := Read("", []byte(c.written))
			_, foundWritten := Definition("", []byte(c.written))
			sameFaults(t, []byte(c.text), []byte(c.written))
			if !reflect.DeepEqual(shared.Tree, written.Tree) {
				t.Errorf("the value is %v, and written out %v", shared.Tree, written.Tree)
			}
			if len(found) > 0 {
				return
			}
			_, foundJSON := Definition("", asJSON(t, shared.Tree))
			sameFaults(t, []byte(c.text), asJSON(t, shared.Tree))
			if diff := onlyIn(faults(foundWritten, true), faults(foundJSON, true)); len(diff) > 0 {
				t.Errorf("written out as YAML there is\n%q\nand not as JSON", diff)
			}
		})
	}
}

func asJSON(t *testing.T, tree any) []byte {
	t.Helper()
	data, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// faults returns what is found, sorted, without the positions.
func faults(found diag.Diagnostics, hints bool) []string {
	var out []string
	for _, d := range found {
		s := d.Code + " " + d.Pointer + " " + d.Message
		if hints {
			s += "\n" + d.Hint
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// onlyIn returns what is in the first list and not in the second.
func onlyIn(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return slices.Contains(b, s) })
}

// exactFinding is a finding with the pointer of what it is about, of which its public
// pointer may have only the beginning.
type exactFinding struct {
	diag.Diagnostic
	exact string
	onKey bool // it is about the key there
}

// exactFindings returns all that is found in a text, before any is left out, by their
// exact pointers.
func exactFindings(t *testing.T, text []byte) (Places, []exactFinding) {
	t.Helper()
	r := &reading{}
	tree, root, _ := r.read(text)
	places := Places{root: root}
	var out []exactFinding
	for i, d := range r.found {
		out = append(out, exactFinding{d, r.exact[i], false})
	}
	if len(r.found) == 0 {
		schema, err := structure.Definition()
		if err != nil {
			t.Fatal(err)
		}
		report := schema.Diagnose(tree, structure.Given{Plain: places.Plain, View: display.Written(places.Own)})
		for i := range report.Len() {
			f := report.Advise(i)
			f.Diagnostic.Hint = told(f.Withheld, f.Hint, f.Hint)
			out = append(out, exactFinding{f.Diagnostic, f.Exact, f.OnKey})
		}
	}
	slices.SortStableFunc(out, func(a, b exactFinding) int {
		return cmp.Or(cmp.Compare(a.exact, b.exact), cmp.Compare(a.Code, b.Code))
	})
	return places, out
}

// sameFaults requires that a text and the same value written out give findings about
// the same subjects, as many of them, with the same codes. They differ only where a
// part is shared: its text is left out of the message and the pointer, and its hint
// tells no edit.
func sameFaults(t *testing.T, shared, written []byte) {
	t.Helper()
	places, inShared := exactFindings(t, shared)
	_, inWritten := exactFindings(t, written)
	if len(inShared) != len(inWritten) {
		t.Fatalf("findings\n%+v\nand written out\n%+v", inShared, inWritten)
	}
	differ := 0
	for i, s := range inShared {
		w := inWritten[i]
		if s.exact != w.exact || s.onKey != w.onKey || s.Code != w.Code || s.Severity != w.Severity {
			t.Errorf("a finding\n%+v\nand written out\n%+v", s, w)
			continue
		}
		if _, ok := withheld(t, w.Hint); ok {
			t.Errorf("%s: written out, and advice is withheld", w.exact)
		}
		if _, ok := withheld(t, s.Hint); !ok && s.Hint != w.Hint {
			t.Errorf("%s: the hint is %q, and written out %q", s.exact, s.Hint, w.Hint)
		}
		if ownText(places, s) {
			if s.Message != w.Message || s.Pointer != w.Pointer {
				t.Errorf("nothing of it is shared:\n%+v\nand written out\n%+v", s, w)
			}
			continue
		}
		differ++
		if s.Pointer != w.Pointer && !strings.HasPrefix(w.Pointer, s.Pointer+"/") {
			t.Errorf("the pointer %q is not on the way to %q", s.Pointer, w.Pointer)
		}
		said := quoted.FindAllString(w.Message, -1)
		for _, word := range quoted.FindAllString(s.Message, -1) {
			if !slices.Contains(said, word) {
				t.Errorf("%s: %q says %s, and written out it is %q", s.exact, s.Message, word, w.Message)
			}
		}
	}
	t.Logf("%d findings, %d of them with a part that is shared", len(inShared), differ)
}

// ownText says whether all that a finding is about is its place's own text: each key
// on the way, and the value where the finding is about that.
func ownText(places Places, f exactFinding) bool {
	for i := range f.exact {
		if f.exact[i] == '/' && i > 0 && !places.Own(f.exact[:i], true) {
			return false
		}
	}
	return places.Own(f.exact, true) && (f.onKey || places.Own(f.exact, false))
}

// TestSharedFixtures compares every fixture that has an anchor, an alias or a merge
// key, and that the schema judges, with its value written as JSON.
func TestSharedFixtures(t *testing.T) {
	files, compared, found := fixtures(t), 0, 0
	for _, name := range names(files) {
		read, _ := Read("", files[name])
		if read.Version != VersionCurrent || read.Tree == nil || read.Places.Plain("", false) {
			continue
		}
		compared++
		_, shared := Definition("", files[name])

		found += len(shared)
		t.Run(name, func(t *testing.T) { sameFaults(t, files[name], asJSON(t, read.Tree)) })
	}
	t.Logf("%d fixtures with %d findings compared with their JSON", compared, found)
	if compared < 5 || found < 5 {
		t.Error("too few for a test")
	}
}

// TestSharedTreeAlone gives the schema the value of each text without the places,
// as a program that holds the value does. What the text was is then of no matter:
// every part may be changed by itself, and gets its advice.
func TestSharedTreeAlone(t *testing.T) {
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	judged := 0
	for _, c := range sharedTexts {
		read, _ := Read("", []byte(c.text))
		if read.Tree == nil {
			continue
		}
		report := schema.Diagnose(read.Tree, structure.Given{View: display.Built()})
		if report.Len() != len(c.found) {
			t.Errorf("%s: %d findings, want %d", c.name, report.Len(), len(c.found))
		}
		for i := range report.Len() {
			judged++
			if f := report.Advise(i); f.Withheld || f.Hint == "" || strings.Contains(f.Hint, display.EditReachesFurther) {
				t.Errorf("%s: %+v", c.name, f)
			}
		}
	}
	t.Logf("%d findings", judged)
	if judged < 20 {
		t.Error("too few for a test")
	}
}

// TestSelection: of many findings the same are kept, in the same order, as if every
// hint had been made before any was left out, and hints are made for no others.
func TestSelection(t *testing.T) {
	// The names go down as the lines go up, so the order of the pointers is not that
	// of the positions.
	var entries strings.Builder
	entries.WriteString("entries:\n")
	for i := range 150 {
		fmt.Fprintf(&entries, "  e%03d: { pth: ./api, triggers: [{ http: { port: %d } }] }\n", 999-i, i%3*40000)
	}
	// Findings that are equal in all that the order looks at: they stand at one
	// anchored text, and their messages cut the long names before they differ.
	var seams strings.Builder
	seams.WriteString("seams:\n  First: &s { provider: 7, callers: [api] }\n")
	for i := range 250 {
		fmt.Fprintf(&seams, "  B%s%03d: *s\n", strings.Repeat("b", 100), 999-i)
	}

	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"names down the lines": sharedStart + entries.String() + seams.String(),
		"equal findings":       sharedStart + seams.String() + entries.String(),
	} {
		read, found := Read("f", []byte(text))
		if len(found) > 0 {
			t.Fatal(name, found)
		}
		asked := 0
		source := func(pointer string, advise bool) (string, string) {
			asked++
			return "it is " + pointer, ""
		}
		report := schema.Diagnose(read.Tree, structure.Given{KeyHints: []structure.KeyHint{source}, Plain: read.Places.Plain, View: display.Written(read.Places.Own)})
		var want diag.Diagnostics
		for i := range report.Len() {
			f := report.Advise(i)
			at := read.position(f.Exact, f.OnKey)
			f.File, f.Line, f.Column = "f", at.Line, at.Column
			f.Hint = told(f.Withheld, f.Hint, f.Hint)
			want = append(want, f.Diagnostic)
		}
		byPointer := slices.Clone(want)
		want.Sort()
		if report.Len() < 400 || slices.Equal(byPointer[:maxFindings], want[:maxFindings]) {
			t.Fatalf("%s: %d findings, and whether the two orders differ: %v", name, report.Len(), !slices.Equal(byPointer[:maxFindings], want[:maxFindings]))
		}
		equal := 0
		for i, d := range want[1:maxFindings] {
			if p := want[i]; d.Line == p.Line && d.Column == p.Column && d.Code == p.Code && d.Message == p.Message {
				equal++
			}
		}
		if name == "equal findings" && equal < maxFindings/2 {
			t.Errorf("%s: only %d", name, equal)
		}
		all := asked
		asked = 0
		_, got := Definition("f", []byte(text), source)
		kept := bound.Cut("f", want, false)
		if !slices.Equal(got, kept) || len(got) != maxFindings {
			t.Errorf("%s: findings\n%+v\nwant\n%+v", name, got, kept)
		}
		unknown := 0
		for _, d := range got {
			if d.Code == diag.DefinitionUnknownKey.String() {
				unknown++
			}
		}
		if asked != unknown {
			t.Errorf("%s: the source of hints was asked %d times for %d unknown keys", name, asked, unknown)
		}
		t.Logf("%s: %d findings, %d of the kept ones equal to the one before; a source asked %d times, and %d for all", name, report.Len(), equal, asked, all)
	}
}

func listed(found []diag.Diagnostic) string {
	var b strings.Builder
	for _, d := range found {
		fmt.Fprintf(&b, "\n%s %q at %d:%d: %s", d.Code, d.Pointer, d.Line, d.Column, d.Hint)
	}
	return b.String()
}
