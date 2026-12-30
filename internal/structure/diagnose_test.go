package structure

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// line writes a diagnostic for comparison: code, pointer and hint.
func line(d Finding) string {
	return strings.TrimPrefix(d.Code, "definition.") + " " + d.Pointer + " | " + d.Hint
}

func lines(ds []Finding) []string {
	var out []string
	for _, d := range ds {
		out = append(out, line(d))
	}
	return out
}

func diagnose(t *testing.T, members string) []Finding {
	t.Helper()
	v := with(t, members)
	checkProposals(t, v)
	return advised(definition(t).Diagnose(v, Given{View: display.Built()}))
}

func TestDiagnose(t *testing.T) {
	entry := func(s string) string { return `"entries":{"web":` + s + `}` }
	trigger := func(s string) string { return entry(`{"triggers":[` + s + `]}`) }
	use := func(s string) string { return entry(`{"uses":[` + s + `]}`) }
	resource := func(s string) string { return `"resources":{"jobs":` + s + `}` }
	target := func(s string) string { return `"targets":{"cloud":{` + s + `}}` }
	long := "a" + strings.Repeat("b", 40)

	for _, tc := range []struct {
		name, members string
		want          []string
	}{
		// The closest key.
		{"a misspelled optional key", resource(`{"type":"queue","retension":"4d"}`),
			[]string{`unknown-key /resources/jobs/retension | did you mean "retention"?`}},
		{"a key in other letter case, beside the key itself", entry(`{"singleton":true,"Singleton":false}`),
			[]string{`unknown-key /entries/web/Singleton | remove it: "singleton" is there as well`}},
		{"a key close to none", entry(`{"dockerfile":"x"}`),
			[]string{`unknown-key /entries/web/dockerfile | remove it and leave an empty map, {}: the keys here are "language", "path", "singleton", "triggers" and "uses"`}},
		{"a key that needs escapes", entry(`{"a/b~c":1}`),
			[]string{`unknown-key /entries/web/a~1b~0c | remove it and leave an empty map, {}: the keys here are "language", "path", "singleton", "triggers" and "uses"`}},
		{"two unknown keys of one object", entry(`{"pat":"x","use":[]}`), []string{
			`unknown-key /entries/web/pat | did you mean "path"?`,
			`unknown-key /entries/web/use | did you mean "uses"?`}},

		// A misspelled key that is required.
		{"a misspelled required key", target(`"runtme":"aws"`),
			[]string{`unknown-key /targets/cloud/runtme | did you mean "runtime"?`}},
		{"two letters swapped", target(`"rutnime":"aws"`),
			[]string{`unknown-key /targets/cloud/rutnime | did you mean "runtime"?`}},
		{"as far as is still close", target(`"rnime":"aws"`),
			[]string{`unknown-key /targets/cloud/rnime | did you mean "runtime"?`}},
		{"one letter too far", target(`"rnim":"aws"`), []string{
			`missing-key /targets/cloud | add "runtime": "docker-compose" or "aws"`,
			`unknown-key /targets/cloud/rnim | remove it and leave an empty map, {}: the keys here are "backend", "composition", "creds_passthrough", "default_composition", "entries", "region", "runtime" and "seams"`}},
		{"one of two missing keys is misspelled", target(`"runtime":"aws","backend":{"buckt":"x"}`), []string{
			`missing-key /targets/cloud/backend | add "lock_table": the table that holds the lock on the state`,
			`unknown-key /targets/cloud/backend/buckt | did you mean "bucket"?`}},
		{"a key required for one type", resource(`{"type":"volume","size_gb":5}`),
			[]string{`unknown-key /resources/jobs/size_gb | did you mean "size_gib"?`}},
		{"a misspelled required key whose value asks for more", resource(`{"tpye":"volume"}`),
			[]string{`unknown-key /resources/jobs/tpye | the closest key here is "type", which takes "db.sql", "queue", "bucket", "cache", "kv", "search" or "volume"`}},
		{"two misspelled keys for one missing", target(`"runtme":"aws","rutnime":"aws"`), []string{
			`unknown-key /targets/cloud/runtme | did you mean "runtime"?`,
			`unknown-key /targets/cloud/rutnime | did you mean "runtime"?`}},
		{"the key is missing from another object", `"targets":{"a":{"runtme":"aws"},"b":{}}`, []string{
			`unknown-key /targets/a/runtme | did you mean "runtime"?`,
			`missing-key /targets/b | add "runtime": "docker-compose" or "aws"`}},

		// Two problems at one place.
		{"a name too long and malformed", `"name":"` + strings.ToUpper(long) + `"`, []string{
			`invalid-name /name | write a name such as "web"`,
			`invalid-name /name | shorten it to 40 characters or fewer`}},
		{"a name too long for both bounds", `"name":"` + long + long + `"`,
			[]string{`invalid-name /name | shorten it to 40 characters or fewer`}},
		{"two missing keys", target(`"runtime":"aws","backend":{}`), []string{
			`missing-key /targets/cloud/backend | add "bucket": the bucket that holds the state`,
			`missing-key /targets/cloud/backend | add "lock_table": the table that holds the lock on the state`}},
		{"a missing and an unlisted value of siblings", use(`{"access":"own"}`), []string{
			`missing-key /entries/web/uses/0 | add "resource": the id of the resource`,
			`invalid-value /entries/web/uses/0/access | write "read", "read-write", "producer", "consumer" or "mount"`}},

		// A choice between forms.
		{"use: the id is meant", use(`"DB"`), []string{`invalid-name /entries/web/uses/0 | write "db"`}},
		{"use: the object is meant", use(`{"resource":"db"}`),
			[]string{`missing-key /entries/web/uses/0 | add "access": "read", "read-write", "producer", "consumer" or "mount"`}},
		{"use: a misspelled key of the object", use(`{"resource":"db","acess":"read"}`),
			[]string{`unknown-key /entries/web/uses/0/acess | did you mean "access"?`}},
		{"use: neither", use(`5`),
			[]string{`wrong-type /entries/web/uses/0 | write the name of a resource or a secret, or a map with the keys "resource" and "access"`}},
		{"trigger: wrong within its kind", trigger(`{"cron":{"schedule":"0 0 * * *","path":"x"}}`),
			[]string{`invalid-value /entries/web/triggers/0/cron/path | write "/x"`}},
		{"trigger: none", trigger(`{}`), []string{`invalid-value /entries/web/triggers/0 | add one of them`}},
		{"trigger: two kinds", trigger(`{"http":{},"queue":{"from":"q"}}`),
			[]string{`invalid-value /entries/web/triggers/0 | give each of them an item of its own in the list`}},
		{"trigger: a misspelled kind", trigger(`{"htpp":{}}`),
			[]string{`unknown-key /entries/web/triggers/0/htpp | did you mean "http"?`}},
		{"trigger: a kind and a misspelled kind", trigger(`{"http":{},"quue":{}}`),
			[]string{`unknown-key /entries/web/triggers/0/quue | remove it: "http" is there, and only one of "cron", "http" and "queue" can be`}},
		{"trigger: a key no kind has", trigger(`{"retry":1}`),
			[]string{`unknown-key /entries/web/triggers/0/retry | the keys here are "cron", "http" and "queue"`}},
		{"trigger: no object", trigger(`"http"`),
			[]string{`wrong-type /entries/web/triggers/0 | write a map with one of the keys "cron", "http" and "queue"`}},
		{"override: an object that states nothing", target(`"runtime":"aws","composition":{"db":{}}`),
			[]string{`invalid-value /targets/cloud/composition/db | add "mode" or "variant"`}},
		{"override: neither form", target(`"runtime":"aws","composition":{"db":1}`),
			[]string{`wrong-type /targets/cloud/composition/db | write "oss-local" or "cloud-managed"`}},

		// Names.
		{"a name in a map", `"entries":{"Web":{}}`, []string{`invalid-name /entries/Web | write "web"`}},
		{"a wagon's name", `"seams":{"billing":{}}`, []string{`invalid-name /seams/billing | write "Billing"`}},
		{"a name in a map, too long", `"entries":{"` + long + long + `":{}}`,
			[]string{`invalid-name /entries/` + long + long + ` | shorten it to 63 characters or fewer`}},
		{"a name no change of case mends", `"entries":{"9":{}}`,
			[]string{`invalid-name /entries/9 | write a name such as "web"`}},

		// Types.
		{"no value where a map may be empty", entry(`null`), []string{`wrong-type /entries/web | write {} to leave it empty`}},
		{"no value where a map may not", `"targets":{"cloud":null}`, []string{`wrong-type /targets/cloud | write a map, with each key and its value`}},
		{"a number that needs quotes", resource(`{"type":"cache","version":16}`),
			[]string{`wrong-type /resources/jobs/version | put it in quotes: "16"`}},
		{"a number quotes do not mend", `"name":5`, []string{`wrong-type /name | write a name such as "web"`}},
		{"a number in quotes", trigger(`{"http":{"port":"80"}}`),
			[]string{`wrong-type /entries/web/triggers/0/http/port | write 80 without the quotes`}},
		{"a word for a truth value", entry(`{"singleton":"yes"}`),
			[]string{`wrong-type /entries/web/singleton | write true or false`}},
		{"one item for a list", entry(`{"uses":"db"}`), []string{`wrong-type /entries/web/uses | write it as a list: ["db"]`}},
		{"a list for a map", `"entries":["web"]`, []string{`wrong-type /entries | write it as a map, with each key and its value`}},
		{"a number with more digits than a float64 holds", trigger(`{"queue":{"from":"q","batch":1.000000000000000001}}`),
			[]string{`wrong-type /entries/web/triggers/0/queue/batch | write a whole number from 1 to 100`}},

		// Values.
		{"an empty map of names", `"targets":{}`, []string{`invalid-value /targets | add a target`}},
		{"a misspelled value", target(`"runtime":"docker_compose"`),
			[]string{`invalid-value /targets/cloud/runtime | did you mean "docker-compose"?`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnose(t, tc.members)
			if !slices.Equal(lines(got), tc.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(lines(got), "\n"), strings.Join(tc.want, "\n"))
			}
			for _, d := range got {
				checkWhole(t, d)
			}
		})
	}
}

// checkWhole checks what every diagnostic has and has not.
func checkWhole(t *testing.T, d Finding) {
	t.Helper()
	if d.Severity != diag.SeverityError || d.Code == "" || d.Message == "" || d.Hint == "" {
		t.Errorf("a part is absent: %+v", d)
	}
	if d.File != "" || d.Line != 0 || d.Column != 0 {
		t.Errorf("has a position: %+v", d)
	}
	for _, term := range []string{"additionalProperties", "patternProperties", "oneOf", "enum", "$defs", "schema", "object", "array", "integer", "^", "{choices}", "{1}"} {
		if strings.Contains(d.Message+d.Hint, term) {
			t.Errorf("%q is no word for an author: %+v", term, d)
		}
	}
}

func TestDiagnoseMessages(t *testing.T) {
	for _, tc := range []struct{ members, want string }{
		{`"nmae":1`, `unknown key "nmae" in the definition`},
		{`"entries":{"web":{"triggers":[{"http":{}},{"http":{"port":0}}]}}`,
			`"http.port" of trigger 2 of the entry "web" cannot be 0: it must be a whole number from 1 to 65535`},
		{`"entries":{"web":{"uses":["db",null]}}`,
			`item 2 of "uses" of the entry "web" has no value: it must be the name of a resource or a secret, or a map with the keys "resource" and "access"`},
		{`"entries":{"{1}":{}}`,
			`"{1}" cannot be the name of an entry: a name here is a lowercase letter, then lowercase letters, digits, "_" or "-"`},
		{`"entries":{"web":{"` + strings.Repeat("k", 500) + `":1}}`,
			`unknown key "` + strings.Repeat("k", longest) + `"... in the entry "web"`},
	} {
		if got := diagnose(t, tc.members); len(got) != 1 || got[0].Message != tc.want {
			t.Errorf("got %+v\nwant the message %s", got, tc.want)
		}
	}
}

// TestDiagnoseSpecials gives each special its place in a definition that is
// otherwise sound.
func TestDiagnoseSpecials(t *testing.T) {
	http := func(k string) string { return `"entries":{"web":{"triggers":[{"http":{"port":80,"` + k + `":true}}]}}` }
	target := func(s string) string { return `"targets":{"cloud":{"runtime":"aws",` + s + `}}` }
	const (
		httpAt = "/entries/web/triggers/0/http/"
		remove = "remove it: this version of the format does not have it"
		modes  = `write "oss-local" or "cloud-managed"`
		places = `write "container" or "external"`
	)
	cases := []struct{ members, want string }{
		{http("public"), "later-version " + httpAt + "public | " + remove},
		{http("domain"), "later-version " + httpAt + "domain | " + remove},
		{http("health"), "later-version " + httpAt + "health | " + remove},
		{http("websockets"), "later-version " + httpAt + "websockets | " + remove},
		{target(`"dns_zone":"example.com"`), "later-version /targets/cloud/dns_zone | " + remove},
		{`"resources":{"x":{"type":"stream"}}`,
			`reserved /resources/x/type | write "db.sql", "queue", "bucket", "cache", "kv" or "search": "volume" needs another change with it`},
		{`"entries":{"web":{"triggers":[{"stream":{}}]}}`, `reserved /entries/web/triggers/0/stream | the keys here are "cron", "http" and "queue"`},
		{target(`"entries":{"web":"lambda"}`), "reserved /targets/cloud/entries/web | " + places},
		{target(`"entries":{"web":"batch"}`), "reserved /targets/cloud/entries/web | " + places},
		{target(`"entries":{"web":"function"}`), "reserved /targets/cloud/entries/web | " + places},
		{`"resources":{"x":{"type":"cache","composition":"by-id"}}`, "reserved /resources/x/composition | " + modes},
		{target(`"default_composition":"by-id"`), "reserved /targets/cloud/default_composition | " + modes},
		{target(`"composition":{"x":"by-id"}`), "reserved /targets/cloud/composition/x | " + modes},
		{target(`"composition":{"x":{"mode":"by-id"}}`), "reserved /targets/cloud/composition/x/mode | " + modes},
		{`"resources":{"x":{"type":"llm"}}`, `declined /resources/x/type | a model is not a resource: an entry calls it from its own code`},
		{`"targets":{"cloud":{"runtime":"fargate"}}`, `invalid-value /targets/cloud/runtime | write "aws"`},
		{target(`"seams":{"Billing":"lambda"}`), `invalid-value /targets/cloud/seams/Billing | write "function"`},
	}
	used := map[string]bool{}
	for _, tc := range cases {
		got := diagnose(t, tc.members)
		if !slices.Equal(lines(got), []string{tc.want}) {
			t.Errorf("%s: got %q, want %q", tc.members, lines(got), tc.want)
		}
		for _, d := range got {
			checkWhole(t, d)
			for _, s := range specials {
				if matches(s.at, tokensOf(d.Pointer)) && strings.Contains(tc.members, `"`+s.value+`"`) || s.value == "" && matches(s.at, tokensOf(d.Pointer)) {
					used[s.at+s.value] = true
				}
			}
		}
	}
	if len(used) != len(specials) || len(cases) != len(specials) {
		t.Errorf("%d cases reach %d of %d specials", len(cases), len(used), len(specials))
	}

	// Beside another kind, a stream trigger is still the reserved one.
	if got := lines(diagnose(t, `"entries":{"web":{"triggers":[{"http":{},"stream":{}}]}}`)); !slices.Equal(got,
		[]string{`reserved /entries/web/triggers/0/stream | remove it: "http" is there, and only one of "cron", "http" and "queue" can be`}) {
		t.Errorf("http and stream: got %q", got)
	}
}

// TestSpecialWordsElsewhere writes the words of the specials where they mean
// nothing special.
func TestSpecialWordsElsewhere(t *testing.T) {
	sound := `"entries":{"lambda":{"uses":["stream","llm"]},"batch":{},"function":{}},
		"resources":{"stream":{"type":"queue"},"llm":{"type":"cache"},"by-id":{"type":"kv"}},
		"targets":{"fargate":{"runtime":"aws","region":"by-id","entries":{"lambda":"container"},"composition":{"by-id":"oss-local"},"seams":{"A":"function"}}}`
	if got := diagnose(t, sound); got != nil {
		t.Errorf("as names: got %q", lines(got))
	}
	for members, code := range map[string]string{
		`"public":true`:                                           "unknown-key",
		`"entries":{"web":{"stream":{}}}`:                         "unknown-key",
		`"entries":{"web":{"dns_zone":"x"}}`:                      "unknown-key",
		`"targets":{"a":{"runtime":"lambda"}}`:                    "invalid-value",
		`"targets":{"a":{"runtime":"aws","seams":{"A":"batch"}}}`: "invalid-value",
		`"resources":{"x":{"type":"by-id"}}`:                      "invalid-value",
		`"resources":{"x":{"type":"kv","variant":"stream"}}`:      "invalid-value",
	} {
		if got := diagnose(t, members); len(got) != 1 || got[0].Code != "definition."+code {
			t.Errorf("%s: got %q, want one %s", members, lines(got), code)
		}
	}
}

// TestKeyHintSources has a source that knows a key and one that knows none. They
// are asked for the hint once, and before that, without advice, where a missing
// key may be the one meant.
func TestKeyHintSources(t *testing.T) {
	const kind, runtme, old = "/targets/a/kind", "/targets/b/runtme", "/old"
	var asked []string
	none := func(q Asked) (string, string) {
		asked = append(asked, fmt.Sprint(q.Pointer, " ", q.Advise))
		return "", "runtime"
	}
	renamed := func(q Asked) (string, string) {
		switch {
		case q.Pointer != kind:
			return "", ""
		case q.Advise:
			return `write "runtime"`, "runtime"
		}
		return "it has another name since version 0.1", "runtime"
	}
	v := with(t, `"targets":{"a":{"kind":"aws"},"b":{"runtme":"aws"}},"old":1`)
	for _, tc := range []struct {
		name  string
		plain func(string, bool) bool
		asked []string // for the hints
		want  []string // the hints
	}{
		{"all plain", nil, []string{old + " true", kind + " true", runtme + " true"}, []string{
			`remove it: the keys here are "caravan", "compose", "default_target", "entries", "name", "output_dir", "resources", "seams", "secrets" and "targets"`,
			`write "runtime"`, `did you mean "runtime"?`}},
		{"one that is not", notPlain(kind), []string{old + " true", kind + " false", runtme + " true"}, []string{
			`remove it: the keys here are "caravan", "compose", "default_target", "entries", "name", "output_dir", "resources", "seams", "secrets" and "targets"`,
			"it has another name since version 0.1", `did you mean "runtime"?`}},
	} {
		asked = nil
		r := definition(t).Diagnose(v, Given{View: display.Built(), KeyHints: []KeyHint{none, renamed}, Plain: tc.plain})
		if want := []string{kind + " false", runtme + " false"}; !slices.Equal(asked, want) {
			t.Errorf("%s: asked for %q at first, want %q", tc.name, asked, want)
		}
		asked = nil
		var got []string
		for _, f := range advise(r) {
			got = append(got, f.Hint)
			if f.Code != "definition.unknown-key" || f.Withheld != (f.Pointer == kind && tc.plain != nil) || f.source != (f.Pointer == kind) {
				t.Errorf("%s: got %+v", tc.name, f)
			}
		}
		if !slices.Equal(got, tc.want) || !slices.Equal(asked, tc.asked) {
			t.Errorf("%s: asked for %q, want %q\ngot\n%s\nwant\n%s", tc.name, asked, tc.asked, strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
		}
	}
}

// TestSourceAsked: a source reads the whole value, and asks about another part than the
// key, both for the hint and for the missing key that the key stands for.
func TestSourceAsked(t *testing.T) {
	const from, path = "/secrets/key/from", "/secrets/key/path"
	source := func(q Asked) (string, string) {
		secret := q.Value.(map[string]any)["secrets"].(map[string]any)["key"].(map[string]any)
		switch {
		case q.Pointer != path || secret["from"] != "store":
			return "", ""
		case !q.Advise || !q.Plain(from, false):
			return `with "store" the key is "id"`, "id"
		}
		return `rename it "id"`, "id"
	}
	v := with(t, `"secrets":{"key":{"from":"store","path":"p"}}`)
	for _, tc := range []struct {
		name  string
		plain func(string, bool) bool
		hint  string
	}{
		{"every part plain", nil, `rename it "id"`},
		{"another part that is not", notPlain(from), `with "store" the key is "id"`},
		{"the key itself is not", notPlain(path), `with "store" the key is "id"`},
	} {
		got := advised(definition(t).Diagnose(v, Given{View: display.Built(), KeyHints: []KeyHint{source}, Plain: tc.plain}))
		if len(got) != 1 || got[0].Exact != path || got[0].Hint != tc.hint {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
	// The control: without the source the missing key is a finding of its own.
	if got := advised(definition(t).Diagnose(v, Given{View: display.Built()})); len(got) != 2 {
		t.Errorf("without a source: got %+v", got)
	}
}

func TestNearest(t *testing.T) {
	for _, tc := range []struct {
		written          string
		known, preferred []string
		want             string
	}{
		{"nmae", []string{"name"}, nil, "name"},
		{"nam", []string{"name"}, nil, "name"},
		{"nm", []string{"name"}, nil, ""},
		{"DefaultTarget", []string{"default_target"}, nil, "default_target"},
		{"default-target", []string{"default_target"}, nil, "default_target"},
		{"abcdefxyz", []string{"abcdefghi"}, nil, "abcdefghi"},
		{"abcdewxyz", []string{"abcdefghi"}, nil, ""},
		{"abcdefghijkwxyz", []string{"abcdefghijklmno"}, nil, ""}, // 4 of 15
		{"x", []string{"id"}, nil, ""},
		{"", []string{"id"}, nil, ""},
		// The smallest distance, then the preferred word, then byte order.
		{"cat", []string{"cut", "bat", "cot"}, nil, "bat"},
		{"cat", []string{"cut", "bat", "cot"}, []string{"cot"}, "cot"},
		{"bats", []string{"bat", "bits", "bats_"}, nil, "bat"},
		{"pathx", []string{"paths", "path"}, []string{"other"}, "path"},
		{strings.Repeat("x", 1<<20), []string{"path"}, nil, ""},
	} {
		known := slices.Clone(tc.known)
		for range 2 { // in either order
			if got := nearest(tc.written, known, tc.preferred); got != tc.want {
				t.Errorf("%.20q among %q, %q preferred: got %q, want %q", tc.written, known, tc.preferred, got, tc.want)
			}
			slices.Reverse(known)
		}
	}
}

func TestDistance(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"", "", 0}, {"", "abc", 3}, {"abc", "", 3}, {"abc", "abc", 0}, {"abc", "acb", 1},
		{"ca", "abc", 3}, {"kitten", "sitting", 3}, {"caf\u00e9", "cafe", 1},
	} {
		if got := distance([]rune(tc.a), []rune(tc.b)); got != tc.want {
			t.Errorf("%q, %q: %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestDiagnoseOrder repeats one call, because the validator reads maps in a
// random order.
func TestDiagnoseOrder(t *testing.T) {
	t.Parallel()
	v := decode(t, `{
		"caravan": "0.1", "name": "Shop", "colour": 1, "aim": 2, "outputdir": "x",
		"entries": {"web": {"uses": ["db", 5, {"resource": "B", "access": "own"}], "port": 80, "triggers": [{"http": {"public": true, "health": 1}, "x": 1}, {"stream": {}, "http": {}, "cron": {}}]}, "job": {"singleton": "yes"}, "A": {}, "B": {}},
		"resources": {"data": {"type": "volume", "retension": "4d"}, "s": {"type": "stream"}},
		"targets": {"local": {}, "cloud": {"runtme": "aws", "backend": {}, "entries": {"web": "lambda"}}}
	}`)
	s := definition(t)
	checkProposals(t, v)
	want := advised(s.Diagnose(v, Given{View: display.Built()}))
	if len(want) != 24 {
		t.Errorf("%d diagnostics, want 24:\n%s", len(want), strings.Join(lines(want), "\n"))
	}
	if !slices.IsSortedFunc(want, func(a, b Finding) int {
		return strings.Compare(a.Pointer+"\x00"+a.Code, b.Pointer+"\x00"+b.Code)
	}) {
		t.Errorf("not sorted:\n%s", strings.Join(lines(want), "\n"))
	}
	for range 300 {
		if got := advised(s.Diagnose(v, Given{View: display.Built()})); !reflect.DeepEqual(got, want) {
			t.Fatalf("got\n%s\nthen\n%s", strings.Join(lines(want), "\n"), strings.Join(lines(got), "\n"))
		}
	}
}

// TestDiagnoseWithoutRule covers failures the definition's schema never gives:
// each is still a diagnostic.
func TestDiagnoseWithoutRule(t *testing.T) {
	const hint = "compare it with the reference of the format"
	for _, tc := range []struct {
		name, schema string
		value        any
		want         diag.Diagnostic
	}{
		{"a refusal without detail", `false`, "x", diag.Diagnostic{Message: "the value of the definition is not valid"}},
		{"a keyword without a rule", `{"properties":{"a":{"multipleOf":2}}}`, map[string]any{"a": json.Number("3")},
			diag.Diagnostic{Pointer: "/a", Message: `the value of "a" is not valid`}},
		{"a pattern without words", `{"properties":{"a":{"pattern":"^z$"}}}`, map[string]any{"a": "b"},
			diag.Diagnostic{Pointer: "/a", Message: `the value of "a" is not valid`}},
		{"no JSON value", `{"type":"string"}`, struct{}{}, diag.Diagnostic{Message: "the value of the definition is not valid"}},
		{"several forms accept", `{"oneOf":[{"type":"string"},{"maxLength":3}]}`, "x",
			diag.Diagnostic{Message: "the value of the definition is not valid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Compile([]byte(tc.schema))
			if err != nil {
				t.Fatal(err)
			}
			tc.want.Severity, tc.want.Code, tc.want.Hint = diag.SeverityError, "definition.invalid-value", hint
			if got := advised(s.Diagnose(tc.value, Given{View: display.Built()})); !reflect.DeepEqual(got, []Finding{{Diagnostic: tc.want, Exact: tc.want.Pointer}}) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// walkSchema calls visit with each object of the schema and its location.
func walkSchema(v any, at string, visit func(at string, n map[string]any)) {
	switch v := v.(type) {
	case map[string]any:
		visit(at, v)
		for k, x := range v {
			walkSchema(x, at+pointer([]string{k}), visit)
		}
	case []any:
		for i, x := range v {
			walkSchema(x, fmt.Sprint(at, "/", i), visit)
		}
	}
}

// TestWordsCoverTheSchema checks the words of this package against the schema:
// a rule for each keyword that can fail, words for each pattern and each choice,
// and none left over.
func TestWordsCoverTheSchema(t *testing.T) {
	s := definition(t)
	leads := []string{"$schema", "$id", "$defs", "$ref", "title", "description", "properties", "patternProperties", "items", "if", "then"}
	keywords, patterns, choices := map[string]bool{}, map[string]bool{}, map[string]bool{}
	walkSchema(s.doc, "#", func(at string, n map[string]any) {
		if strings.HasSuffix(at, "properties") || strings.HasSuffix(at, "/$defs") {
			return // its keys are names, not keywords
		}
		if strings.HasSuffix(at, "/patternProperties") {
			for p := range n {
				patterns[p] = true
			}
			return
		}
		for k, x := range n {
			if !slices.Contains(leads, k) {
				keywords[k] = true
			}
			if k == "pattern" {
				patterns[x.(string)] = true
			}
			if k == "oneOf" {
				choices[at+"/oneOf"] = true
				for _, key := range s.knownKeys(at + "/oneOf") {
					if !strings.Contains(unions[at+"/oneOf"], quote(key)) {
						t.Errorf("the words for %s do not name %q", at, key)
					}
				}
			}
		}
	})
	equal := func(what string, got, want []string) {
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: this package has\n%q\nthe schema has\n%q", what, got, want)
		}
	}
	equal("keywords", slices.Collect(maps.Keys(rules)), slices.Sorted(maps.Keys(keywords)))
	equal("choices", slices.Collect(maps.Keys(unions)), slices.Sorted(maps.Keys(choices)))
	var have []string
	for _, f := range forms {
		have = append(have, f.pattern.String())
		if !f.pattern.MatchString(f.example) {
			t.Errorf("%q is no example of %s", f.example, f.pattern)
		}
		if f.anyLength == nil {
			continue
		}
		at := strings.Repeat(f.example[:1], f.most)
		if !f.pattern.MatchString(at) || f.pattern.MatchString(at+at[:1]) || !f.anyLength.MatchString(at+at[:1]) {
			t.Errorf("%s does not end at %d characters", f.pattern, f.most)
		}
	}
	equal("patterns", have, slices.Sorted(maps.Keys(patterns)))
}

// TestOnKey has, for each code that can be about either, both.
func TestOnKey(t *testing.T) {
	target := func(s string) string { return `"targets":{"cloud":{` + s + `}}` }
	trigger := func(s string) string { return `"entries":{"web":{"triggers":[` + s + `]}}` }
	for _, tc := range []struct {
		name, members, code, pointer string
		onKey                        bool
	}{
		{"an unknown key", `"entries":{"web":{"dockerfile":1}}`, "unknown-key", "/entries/web/dockerfile", true},
		{"a misspelled required key", target(`"runtme":"aws"`), "unknown-key", "/targets/cloud/runtme", true},
		{"a key no trigger has", trigger(`{"retry":1}`), "unknown-key", "/entries/web/triggers/0/retry", true},
		{"a later key", trigger(`{"http":{"public":true}}`), "later-version", "/entries/web/triggers/0/http/public", true},
		{"a stream trigger", trigger(`{"stream":{}}`), "reserved", "/entries/web/triggers/0/stream", true},
		{"a reserved placement", target(`"runtime":"aws","entries":{"web":"lambda"}`), "reserved", "/targets/cloud/entries/web", false},
		{"a reserved type", `"resources":{"x":{"type":"stream"}}`, "reserved", "/resources/x/type", false},
		{"a declined type", `"resources":{"x":{"type":"llm"}}`, "declined", "/resources/x/type", false},
		{"a renamed value", target(`"runtime":"fargate"`), "invalid-value", "/targets/cloud/runtime", false},
		{"an invalid name of a member", `"entries":{"Web":{}}`, "invalid-name", "/entries/Web", true},
		{"an invalid id as a value", `"default_target":"Cloud"`, "invalid-name", "/default_target", false},
		{"a name too long", `"name":"` + strings.Repeat("a", 41) + `"`, "invalid-name", "/name", false},
		{"a missing key", target(``), "missing-key", "/targets/cloud", false},
		{"a wrong type", `"entries":{"web":null}`, "wrong-type", "/entries/web", false},
		{"an unlisted value", `"resources":{"x":{"type":"table"}}`, "invalid-value", "/resources/x/type", false},
		{"no kind of trigger", trigger(`{}`), "invalid-value", "/entries/web/triggers/0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnose(t, tc.members)
			if len(got) != 1 || got[0].Code != "definition."+tc.code || got[0].Pointer != tc.pointer || got[0].OnKey != tc.onKey {
				t.Errorf("got %+v, want one %s at %s with OnKey %t", got, tc.code, tc.pointer, tc.onKey)
			}
		})
	}

	// A hint from a source leaves the finding on the key.
	source := func(Asked) (string, string) { return "renamed", "" }
	if got := advised(definition(t).Diagnose(with(t, `"old":1`), Given{View: display.Built(), KeyHints: []KeyHint{source}})); len(got) != 1 || !got[0].OnKey || got[0].Hint != "renamed" {
		t.Errorf("with a source: got %+v", got)
	}
}

// TestReturns: a source is told what the caller returns once the caller has said it, and not
// before.
func TestReturns(t *testing.T) {
	var told [][]string
	source := func(q Asked) (string, string) {
		told = append(told, q.Returned)
		return "", ""
	}
	r := definition(t).Diagnose(with(t, `"old":1,"older":1,"oldest":1`), Given{View: display.Built(), KeyHints: []KeyHint{source}})
	r.Advise(0)
	r.Returns([]int{2, 0})
	r.Advise(0)
	r.Returns(nil)
	r.Advise(1)
	n := len(told)
	if n < 3 || told[n-3] != nil || !slices.Equal(told[n-2], []string{r.Finding(2).Exact, r.Finding(0).Exact}) || told[n-1] == nil || len(told[n-1]) > 0 {
		t.Errorf("told %q", told)
	}
}
