package structure

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/display"
)

// TestHintsThatWouldNotDo holds the cases in which the obvious change is refused
// or would be a guess.
func TestHintsThatWouldNotDo(t *testing.T) {
	entry := func(s string) string { return `"entries":{"web":{` + s + `}}` }
	trigger := func(s string) string { return entry(`"triggers":[` + s + `]`) }
	resource := func(s string) string { return `"resources":{"x":{` + s + `}}` }
	target := func(s string) string { return `"targets":{"cloud":{"runtime":"aws",` + s + `}}` }
	const (
		kinds = `only one of "cron", "http" and "queue" can be`
		uses  = `write a list, in which each item is the name of a resource or a secret, or a map with the keys "resource" and "access"`
		port  = `write a whole number from 1 to 65535`
		path  = `write a URL path such as "/tick"`
	)
	cron := func(p string) string { return trigger(`{"cron":{"schedule":"0 0 * * *","path":"` + p + `"}}`) }

	for _, tc := range []struct{ name, members, want string }{
		{"a number out of range without its quotes", trigger(`{"queue":{"from":"q","batch":"500"}}`), `write a whole number from 1 to 100`},
		{"a zero", trigger(`{"http":{"port":"0"}}`), port},
		{"a port too large", trigger(`{"http":{"port":"99999"}}`), port},
		{"a number too long to be one", trigger(`{"http":{"port":"` + strings.Repeat("9", 400) + `"}}`), port},
		{"an item that is not one: a trigger", entry(`"triggers":"http"`),
			`write a list, in which each item is a map with one of the keys "cron", "http" and "queue"`},
		{"an item that is not one: a number", entry(`"uses":5`), uses},
		{"an item that is not one: a truth value", entry(`"uses":true`), uses},
		{"an item that is not one: a name of the wrong form", entry(`"uses":"Db"`), uses},
		{"an item that is not one: an extension", resource(`"type":"db.sql","extensions":5`), `write a list, in which each item is text`},
		{"a map that is an item", entry(`"triggers":{"http":{}}`), `write it as the one item of a list`},
		{"a map that is not one", entry(`"triggers":{}`),
			`write a list, in which each item is a map with one of the keys "cron", "http" and "queue"`},

		{"a misspelled second kind", trigger(`{"http":{},"queu":{"from":"q"}}`),
			`remove it, or give it an item of its own in the list, as "queue": "http" is there, and ` + kinds},
		{"a stream beside a kind", trigger(`{"http":{},"stream":{}}`), `remove it: "http" is there, and ` + kinds},
		{"another key beside a kind", trigger(`{"http":{},"retry":1}`), `remove it: "http" is there, and ` + kinds},
		{"a stream alone", trigger(`{"stream":{}}`), `the keys here are "cron", "http" and "queue"`},
		{"the only key, where one is needed", target(`"composition":{"x":{"kind":"redis"}}`), `the keys here are "mode" and "variant"`},

		{"the right key with a wrong value", resource(`"type":"queue","retension":4`), `the closest key here is "retention", which takes a duration`},
		{"the right required key with a wrong value", `"targets":{"cloud":{"runtme":"fargate"}}`,
			`the closest key here is "runtime", which takes "docker-compose" or "aws"`},
		{"a kind with a wrong value", trigger(`{"htpp":null}`), `the closest key here is "http", which takes a map`},
		{"a name for a wrong value", `"entries":{"Web":null}`, `a name of that form is "web"`},
		{"a name that is taken", `"entries":{"web":{},"Web":{}}`, `write a name such as "web"`},

		{"an address for a path", cron("http://h/tick"), path},
		{"a host for a path", cron("example.com/tick"), path},
		{"a host and a port for a path", cron("localhost:80/tick"), path},
		{"a path without its first stroke", cron("jobs/tick.json"), `write "/jobs/tick.json"`},
		{"an address with strokes the other way", `"output_dir":"http:\\\\h"`, `write a path from the definition's directory, which is "."`},

		{"a value of the opposite meaning", target(`"entries":{"web":"internal"}`), `write "container" or "external"`},
		{"a slip in a value", target(`"entries":{"web":"contaner"}`), `did you mean "container"?`},
		{"a value in capitals", target(`"entries":{"web":"External"}`), `did you mean "external"?`},
		{"a slip that asks for another key", resource(`"type":"volum"`), `the closest value here is "volume"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnose(t, tc.members)
			if len(got) != 1 || got[0].Hint != tc.want {
				t.Errorf("got %q, want one with the hint\n%s", lines(got), tc.want)
			}
			for _, d := range got {
				checkWhole(t, d)
			}
		})
	}
}

// TestItemsWithSeveralKinds has triggers of which part has to go elsewhere. Each
// way out in a hint does on its own, and one that does not is left out.
func TestItemsWithSeveralKinds(t *testing.T) {
	const (
		at       = "/entries/web/triggers/0"
		there    = `: "http" is there, and only one of "cron", "http" and "queue" can be`
		each     = `invalid-value ` + at + ` | give each of them an item of its own in the list`
		describe = `invalid-value ` + at + ` | exactly one of "cron", "http" and "queue" can be here`
	)
	for _, tc := range []struct {
		name, item string
		want       []string
	}{
		{"a misspelled kind that is sound", `{"http":{},"queu":{"from":"q"}}`,
			[]string{`unknown-key ` + at + `/queu | remove it, or give it an item of its own in the list, as "queue"` + there}},
		{"a misspelled kind that lacks a key", `{"http":{},"queu":{}}`, []string{`unknown-key ` + at + `/queu | remove it` + there}},
		{"a misspelled kind with a wrong value", `{"http":{},"queu":{"from":5}}`, []string{`unknown-key ` + at + `/queu | remove it` + there}},
		{"a misspelled kind that is there as well", `{"http":{},"htpp":{"port":80}}`,
			[]string{`unknown-key ` + at + `/htpp | remove it: "http" is there as well`}},
		{"two kinds", `{"http":{"port":80},"queue":{"from":"q"}}`, []string{each}},
		{"three kinds", `{"http":{},"queue":{"from":"q"},"cron":{"schedule":"0 0 * * *","path":"/tick"}}`, []string{each}},
		// A change that adds to what is wrong with the item is no way out.
		{"two kinds and a misspelled third that is sound", `{"http":{"port":1},"queue":{"from":"a"},"crn":{"path":"/","schedule":"a"}}`, []string{describe,
			`unknown-key ` + at + `/crn | remove it, or give it an item of its own in the list, as "cron": "http" and "queue" are there, and only one of "cron", "http" and "queue" can be`}},
		{"two kinds and a misspelled third with no value", `{"http":{"port":1},"queue":{"from":"a"},"crn":null}`, []string{describe,
			`unknown-key ` + at + `/crn | remove it: "http" and "queue" are there, and only one of "cron", "http" and "queue" can be`}},
		{"two misspelled kinds", `{"htpp":{},"crn":{"path":"/","schedule":"a"}}`, []string{
			`unknown-key ` + at + `/crn | did you mean "cron"?`, `unknown-key ` + at + `/htpp | did you mean "http"?`}},
		{"two kinds, the first wrong", `{"http":{"port":0},"queue":{"from":"q"}}`, []string{describe}},
		{"two kinds, the second wrong", `{"http":{},"queue":{}}`, []string{describe}},
		{"two kinds and a third key", `{"http":{},"queue":{"from":"q"},"stream":{}}`, []string{describe,
			`reserved ` + at + `/stream | remove it: "http" and "queue" are there, and only one of "cron", "http" and "queue" can be`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lines(diagnose(t, `"entries":{"web":{"triggers":[`+tc.item+`]}}`)); !slices.Equal(got, tc.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestProposalMustPassTheSchema gives the one place a proposal passes through
// some that the schema refuses.
func TestProposalMustPassTheSchema(t *testing.T) {
	s := definition(t)
	v := with(t, `"output_dir":5,"nmae":"x"`)
	var number, key fault
	r := s.Diagnose(v, Given{View: display.Built()})
	for _, f := range s.Check(v) {
		if f.Member == "" {
			number = r.fault(problem{Failure: f})
		} else {
			key = r.fault(problem{Failure: f})
		}
	}
	good, bad := write("out"), write("/out")
	long := write(strings.Repeat("a", longest+1))
	rename := func(k string) offer { return propose(proposal{action: renameKey, key: k}) }
	add := func(k string) offer { return propose(proposal{action: addKey, key: k, value: "x"}) }
	for _, tc := range []struct {
		name   string
		at     fault
		offers []offer
		want   string
		ways   int
	}{
		{"none", number, nil, "words", 0},
		{"one that fits", number, []offer{propose(good)}, `write "out"`, 1},
		{"the value as it was", number, []offer{propose(write(5))}, "words", 0},
		{"another wrong value", number, []offer{propose(bad)}, "words", 0},
		{"a wrong one, then one that fits", number, []offer{propose(bad), propose(good)}, `write "out"`, 1},
		{"a wrong one beside one that fits", number, []offer{propose(bad, good)}, `write "out"`, 1},
		{"two that fit beside a wrong one", number, []offer{propose(good, bad, write("dist"))}, `write "out" or "dist"`, 2},
		{"two that fit, one after the other", number, []offer{propose(good), propose(write("dist"))}, `write "out"`, 1},
		{"one too long to give whole", number, []offer{propose(long)}, "words", 0},
		{"one too long beside one that fits", number, []offer{propose(long, good)}, `write "out"`, 1},
		{"a key that is there", key, []offer{rename("name")}, "words", 0},
		{"a key as unknown", key, []offer{rename("other")}, "words", 0},
		{"a key that takes another value", key, []offer{rename("resources")}, "words", 0},
		{"a key gone", key, []offer{propose(proposal{action: removeKey})}, "remove it", 1},
		{"a key gone, with the reason", key, []offer{{ways: []proposal{{action: removeKey}}, why: "it is late"}}, "remove it: it is late", 1},
		{"an item of its own where there is no list", key, []offer{propose(proposal{action: moveKey, key: "name"})}, "words", 0},
		{"a key added to what is no map", number, []offer{add("name")}, "words", 0},
	} {
		got, made := tc.at.choose(advice{words: "words", offers: tc.offers})
		if got != tc.want || len(made) != tc.ways {
			t.Errorf("%s: got %q, which proposes %+v; want %q and %d", tc.name, got, made, tc.want, tc.ways)
		}
	}
}

// TestRemovalThatEmptiesAMap has keys that are alone in their map, and some that
// are not. Where nothing is left, the hint says what to write.
func TestRemovalThatEmptiesAMap(t *testing.T) {
	const entry = `the keys here are "language", "path", "singleton", "triggers" and "uses"`
	for members, want := range map[string]string{
		`"entries":{"web":{"dockerfile":1}}`:                            "remove it and leave an empty map, {}: " + entry,
		`"entries":{"web":{"dockerfile":1,"language":"go"}}`:            "remove it: " + entry,
		`"entries":{"web":{"triggers":[{"http":{"public":true}}]}}`:     "remove it and leave an empty map, {}: this version of the format does not have it",
		`"entries":{"web":{"triggers":[{"http":{"a":1,"port":80}}]}}`:   `remove it: the only key here is "port"`,
		`"entries":{"web":{"triggers":[{"http":{},"retry":{"in":1}}]}}`: `remove it: "http" is there, and only one of "cron", "http" and "queue" can be`,
	} {
		if got := diagnose(t, members); len(got) != 1 || got[0].Hint != want {
			t.Errorf("%s: got %q, want the hint %q", members, lines(got), want)
		}
	}
	// A key that leaves an item with nothing in it has no item of its own to go to.
	v := with(t, `"entries":{"web":{"triggers":[{"http":{}}]}}`)
	r := definition(t).Diagnose(v, Given{View: display.Built()})
	f := r.fault(problem{Failure: Failure{Pointer: "/entries/web/triggers/0", Keyword: "additionalProperties", Member: "http"}})
	if got := f.try(proposal{action: moveKey, key: "http"}); got != refused {
		t.Errorf("the only key of an item, moved: %d, want refused", got)
	}
}

// TestTriggersOfAllSorts follows the hints for triggers of up to three keys, with
// each key right, misspelled or unknown, and each value right, wrong or absent.
func TestTriggersOfAllSorts(t *testing.T) {
	t.Parallel()
	keys := []string{"http", "queue", "cron", "htpp", "queu", "crn", "stream", "retry"}
	values := func(key string) []any {
		right := map[string]any{"path": "/", "schedule": "a"}
		switch key[0] {
		case 'h':
			right = map[string]any{"port": json.Number("1")}
		case 'q':
			right = map[string]any{"from": "a"}
		}
		return []any{right, map[string]any{"no": json.Number("1")}, nil}
	}
	n, proposals := 0, 0
	var add func(item map[string]any, from int)
	add = func(item map[string]any, from int) {
		v := with(t, "").(map[string]any)
		v["entries"] = map[string]any{"web": map[string]any{"triggers": []any{item}}}
		n++
		proposals += checkProposals(t, v)
		if t.Failed() {
			t.Fatalf("%v", item)
		}
		for i := from; i < len(keys) && len(item) < 3; i++ {
			for _, x := range values(keys[i]) {
				more := maps.Clone(item)
				more[keys[i]] = x
				add(more, i+1)
			}
		}
	}
	add(map[string]any{}, 0)
	t.Logf("%d triggers; %d proposals followed", n, proposals)
}

// TestSpelling reads what a hint writes, as JSON and as YAML.
func TestSpelling(t *testing.T) {
	t.Parallel()
	for r := rune(0); r <= 0x2FFFF; r++ {
		if r >= 0xD800 && r < 0xE000 || r > 0x3000 && r < 0xD700 {
			continue // halves of a pair, and letters
		}
		text := "a" + string(r) + "b"
		written, ok := shown(text)
		if !ok {
			if r <= 0xFFFF {
				t.Fatalf("%U is not told", r)
			}
			continue
		}
		var fromJSON string
		if err := json.Unmarshal([]byte(written), &fromJSON); err != nil || fromJSON != text {
			t.Fatalf("%U: JSON reads %s as %q: %v", r, written, fromJSON, err)
		}
		if r > 0x3000 && r%64 != 0 {
			continue
		}
		var fromYAML string
		if err := yaml.Unmarshal([]byte(written), &fromYAML); err != nil || fromYAML != text {
			t.Fatalf("%U: YAML reads %s as %q: %v", r, written, fromYAML, err)
		}
	}
	for _, text := range []string{"a\U000E0001b", "a\xffb", "a\xe2\x82"} {
		if written, ok := shown(text); ok || !strings.HasPrefix(written, `"a\`) {
			t.Errorf("%q has no spelling that JSON and YAML share: got %s, %t", text, written, ok)
		}
	}
	for path, want := range map[string]string{
		"a\\b\x7f\a\v":        `write "a/b\u007f\u0007\u000b"`,
		"a\\b\U000E0001":      `write a path from the definition's directory, which is "."`,
		"a\\b \"c\"\té\u2028": `write "a/b \"c\"\té\u2028"`,
	} {
		v := with(t, "").(map[string]any)
		v["output_dir"] = path
		if got := advised(definition(t).Diagnose(v, Given{View: display.Built()})); len(got) != 1 || got[0].Hint != want {
			t.Errorf("%q: got %q, want the hint %q", path, lines(got), want)
		}
	}
}

func TestSlip(t *testing.T) {
	placements := []string{"container", "external", "aws", "docker-compose"}
	for written, want := range map[string]string{
		"internal": "", "contaner": "container", "Container": "container", "contianer": "container", "contanr": "",
		"docker_compose": "docker-compose", "AWS": "aws", "aw": "", "awz": "", "": "",
	} {
		if got := slip(written, placements); got != want {
			t.Errorf("%q: got %q, want %q", written, got, want)
		}
	}
	if got := slip("batches", []string{"patches", "matches"}); got != "" {
		t.Errorf("between two as near: got %q, want none", got)
	}
}

// TestProposalsInALargeValue has a proposal to try for each of many findings.
// How often the schema is asked grows with the findings only.
func TestProposalsInALargeValue(t *testing.T) {
	t.Parallel()
	const n = 4000
	entries, junk := map[string]any{}, map[string]any{}
	for i := range n {
		entries[fmt.Sprint("e", i)] = map[string]any{"uses": "db"}
		junk[fmt.Sprint("k", i)] = 1
	}
	entries["junk"] = junk
	v := with(t, "").(map[string]any)
	v["entries"] = entries
	r := definition(t).Diagnose(v, Given{View: display.Built()})
	got := advise(r)
	proposals := 0
	for _, f := range got {
		if len(f.proposes) > 0 {
			proposals++
		}
	}
	if len(got) != 2*n || proposals != 2*n {
		t.Errorf("%d findings and %d proposals, want %d of each", len(got), proposals, 2*n)
	}
	if r.checks > 1+4*len(got) {
		t.Errorf("%d checks for %d findings", r.checks, len(got))
	}
	t.Logf("%d findings, each with a proposal; %d checks", len(got), r.checks)
}
