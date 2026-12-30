package fate

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// Small files in which two offers meet, each followed in every order there is.

const twoPlaced = "targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}\n"

// everyEnd follows the chosen offers one at a time, with a check after each, in every order,
// and returns the files that this can end in.
func everyEnd(t *testing.T, text string, number int) []string {
	t.Helper()
	ends := map[string]bool{}
	seen := map[string]bool{}
	var walk func(s step)
	walk = func(s step) {
		if now := textOfTree(t, inValue(s.tree)); seen[now] {
			return
		} else if seen[now] = true; len(s.choices(t, number)) == 0 {
			ends[now] = true
			return
		}
		for _, o := range s.choices(t, number) {
			walk(s.next(t, o.edits))
		}
	}
	walk(checked(t, text))
	return sortedKeys(ends)
}

// oneEnd says that every order, and report after report, comes to one file, and returns it.
func oneEnd(t *testing.T, name, text string, number int) step {
	t.Helper()
	if formerPlan(text) == nil {
		t.Errorf("%s: the old parser refuses the file", name)
	}
	way, _ := checked(t, text).toTheEnd(t, number)
	last := way[len(way)-1]
	if ends := everyEnd(t, text, number); len(ends) != 1 || ends[0] != textOfTree(t, inValue(last.tree)) {
		t.Errorf("%s: report after report ends in\n%s\nand one offer after another in\n%s", name, textOfTree(t, inValue(last.tree)), strings.Join(ends, "\n"))
	}
	return last
}

// To take the "name" of a secret away gives it the name of its id.
func TestNameOfAnID(t *testing.T) {
	const file = "name: s\nentries: {api: {uses: [db, database-url]}, web: {}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {database-url: {from: env, name: OTHER, path: ''}}\n"
	for name, targets := range map[string]string{
		"both entries are placed": twoPlaced,
		"the map leaves one out":  "targets: {dev: {runtime: docker-compose, entries: {web: container}}}\n",
	} {
		for number := range 2 {
			last := oneEnd(t, name, file+targets, number)
			if twice := doubled(last.tree); len(twice) > 0 {
				t.Errorf("%s, choice %d: %q", name, number, twice)
			}
		}
		s := checked(t, file+targets)
		wants(t, told(t, s, "secret-path-environment renamed /secrets/database-url/path"), name, 1,
			[]string{"one setting name", `the resource "db"`, `the secret "database-url"`, `remove "path" to keep "name"`}, []string{"remove both"})
	}
	// Under another id it takes nothing from anything.
	s := checked(t, strings.ReplaceAll(file, "database-url", "token")+twoPlaced)
	wants(t, told(t, s, "secret-path-environment renamed /secrets/token/path"), "another id", 2, []string{"remove both"}, nil)
}

// A resource that does not say its names in a form that can be read comes to no entry, and
// what else does is not held by it. Once that is corrected all of it does.
func TestNamesThatCannotBeRead(t *testing.T) {
	for _, settings := range []string{"{url: }", "5", "[url]", "{url: 7}"} {
		text := "name: s\nentries: {api: {}, web: {}}\nresources: {f: {type: cache, settings: " + settings + "}}\nsecrets: {s3: {from: env}}\n" +
			"seams: {Embed: {impl: x, provider: api, uses: [f]}, Render: {impl: x, provider: api, uses: [s3]}}\n" + twoPlaced
		for number := range 2 {
			last := oneEnd(t, settings, text, number)
			if got := textOfTree(t, last.f.entry("api")["uses"]); got != `["s3"]` {
				t.Errorf("%s: the entry uses %s", settings, got)
			}
			last = oneEnd(t, settings, strings.Replace(text, settings, "{url: FINE}", 1), number)
			if got := len(listOf(last.f.entry("api")["uses"])); got != 2 {
				t.Errorf("%s: the entry uses %d things once that is corrected", settings, got)
			}
		}
		s := checked(t, text)
		wants(t, told(t, s, "wagon-uses dropped /seams/Embed/uses"), settings, 0, []string{`the resource "f"`, "in a form that can be read", "correct it first"}, nil)
		wants(t, told(t, s, "wagon-uses dropped /seams/Render/uses"), settings, 1, []string{"s3"}, []string{"in a form that can be read"})
	}
}

// An item that has several keys is not removed for what one of them names.
func TestResourceOfATriggerWithSeveralKeys(t *testing.T) {
	const rest = ", web: {}}\nresources: {ev: {type: stream}, jobs: {type: queue}}\nname: s\n" + twoPlaced
	for _, c := range []struct {
		item  string
		waits bool // the key that was read names the resource
	}{
		{"{http: {port: 80}, stream: {from: ev}}", false},
		{"{stream: {from: ev}, http: {port: 80}}", true},
		{"{queue: {from: ev}, cron: {schedule: '* * * * *', path: /t}}", true},
		{"{cron: {schedule: '* * * * *', path: /t}, queue: {from: ev}}", false},
		{"{stream: {from: ev}}", false},
	} {
		text := "entries: {api: {triggers: [" + c.item + "]}" + rest
		oneEnd(t, c.item, text, 0)
		s := checked(t, text)
		gone := told(t, s, "resource-stream not-carried /resources/ev/type")
		several := strings.Contains(c.item, "http") || strings.Contains(c.item, "cron")
		if c.waits {
			wants(t, gone, c.item, 0, []string{"a trigger with several keys", "check the definition again"}, []string{"every trigger"})
			continue
		}
		wants(t, gone, c.item, 1, []string{"every trigger that reads from it"}, []string{"every trigger and"})
		for _, e := range gone.offers[0].edits {
			if several && strings.Contains(e.Pointer, "/triggers/") {
				t.Errorf("%s: the resource takes %s with it", c.item, e.Pointer)
			}
		}
	}
	// Where the file states its version each key counts, and the item has a finding of its own.
	for _, item := range []string{"{http: {port: 80}, stream: {from: ev}}", "{stream: {from: ev}, queue: {from: jobs}}"} {
		f := fileOf(t, "caravan: '0.1'\nentries: {api: {triggers: ["+item+"]}"+rest)
		hint, _ := HintsOf(f.tree, nil).Hint("/resources/ev/type", true)
		if !strings.Contains(hint, "a trigger with several keys") || strings.Contains(hint, "every trigger") {
			t.Errorf("%s: %q", item, hint)
		}
	}
	hint, _ := HintsOf(fileOf(t, "caravan: '0.1'\nentries: {api: {triggers: [{stream: {from: ev}}]}"+rest).tree, nil).Hint("/resources/ev/type", true)
	if !strings.Contains(hint, "every trigger that reads from it") {
		t.Errorf("one key: %q", hint)
	}
}

// waitsForNothing returns the findings that send the author to another change at the same
// place where no finding shows one.
func waitsForNothing(s step) []string {
	var out []string
	for i, f := range s.found {
		if !slices.ContainsFunc(s.told[i].reasons, func(why reason) bool { return why.kind == needsTurn }) {
			continue
		}
		mine := f.row.advise(s.f, f.hit).offers
		meets := slices.ContainsFunc(s.told, func(other counsel) bool {
			return slices.ContainsFunc(other.offers, func(o offer) bool {
				return slices.ContainsFunc(o.edits, func(e edit.Edit) bool {
					return slices.ContainsFunc(mine, func(a offer) bool {
						return slices.ContainsFunc(a.edits, func(b edit.Edit) bool { return inside(e.Pointer, b.Pointer) || inside(b.Pointer, e.Pointer) })
					})
				})
			})
		})
		if !meets {
			out = append(out, label(f))
		}
	}
	return out
}

func TestWaitsForWhatIsShown(t *testing.T) {
	const text = "{entries: {job: {triggers: [{queue: {from: e}}]}, worker: {triggers: [{queue: {from: d}}, {stream: {from: e}}]}}, name: shop, resources: {d: {type: stream}, e: {type: stream}}, " +
		"targets: {prod: {default_composition: by-id, runtime: docker-compose}, t4: {backend: {bucket: b, lock_table: l}, composition: {d: oss-local}, creds_passthrough: true, default_composition: cloud-managed, region: eu-west-1, runtime: docker-compose}}}"
	s := checked(t, text)
	if out := waitsForNothing(s); len(out) > 0 {
		t.Errorf("nothing is shown that these wait for: %q", out)
	}
	wants(t, told(t, s, "queue-from changed /entries/job/triggers/0/queue/from"), "a trigger that waits", 1, []string{`"default_composition" of the target`, "check the definition again"}, nil)
	oneEnd(t, "a trigger that waits", text, 0)
}

// The whole answer and the findings alone give one hint for one finding.
func TestHintOfEachAnswer(t *testing.T) {
	try := func(text string) (several bool) {
		r := read(t, text)
		whole, alone := Unversioned("f", r.Tree, r.Places), Check("f", r.Tree, r.Places)
		if len(whole) != len(alone)+1 {
			return false // it is cut
		}
		for i := range alone {
			if alone[i] != whole[i+1] {
				t.Errorf("%s\n%s %s\n  the whole answer: %s\n  the findings: %s", text, alone[i].Code, alone[i].Pointer, whole[i+1].Hint, alone[i].Hint)
				return true
			}
		}
		return true
	}
	if !try("{entries: {job: {uses: [b]}}, name: shop, resources: {a: {type: bucket}, b: {type: bucket}}, targets: {dev: {composition: {b: {kind: minio}}, default_composition: cloud-managed, runtime: docker-compose}, prod: {composition: {b: by-id}, runtime: docker-compose}}}") {
		t.Error("the file is cut")
	}
	whole := 0
	for _, crowded := range []bool{false, true} {
		m := maker{rand.New(rand.NewSource(4))}
		for range filesOfEachHint {
			if text, _ := m.accepted(t, crowded); try(text) {
				whole++
			}
		}
	}
	if t.Logf("%d of %d files have a list that is not cut", whole, 2*filesOfEachHint); whole < 2*filesOfEachHint*5/6 {
		t.Error("too few to show anything")
	}
}

// Two offers that each write a whole list where one is written that holds nothing.
func TestListsInPlaceOfNothing(t *testing.T) {
	const text = "entries: {api: {uses: USES}}\nsecrets: {one: {from: env}, two: {from: env}}\nseams: {Embed: {impl: x, uses: [one]}, Render: {impl: x, uses: [two]}}\n"
	for uses, both := range map[string]bool{"": false, "~": false, "[]": true} {
		s := checked(t, strings.ReplaceAll(text, "USES", uses))
		offers := s.choices(t, 0)
		a, _ := byHand(s.tree, offers)
		slices.Reverse(offers)
		b, _ := byHand(s.tree, offers)
		if where := differ(a, b); where != "" {
			t.Errorf("%q: two orders differ in %s", uses, where)
		}
		shown := len(told(t, s, "wagon-uses dropped /seams/Render/uses").offers)
		if len(told(t, s, "wagon-uses dropped /seams/Embed/uses").offers) != 1 || (shown == 1) != both {
			t.Errorf("%q: %d offers for the second wagon", uses, shown)
		}
		if got := len(mapOf(everyEndTree(t, s))); got != 2 {
			t.Errorf("%q: the entry has %d of the two in the end", uses, got)
		}
	}
}

// everyEndTree returns what the entry "api" uses in the end, as a set.
func everyEndTree(t *testing.T, s step) any {
	way, _ := s.toTheEnd(t, 0)
	out := map[string]any{}
	for _, item := range listOf(way[len(way)-1].f.entry("api")["uses"]) {
		out[usedID(item)] = true
	}
	return out
}

// inside says whether a place is another one or in it.
func inside(pointer, part string) bool {
	return pointer == part || strings.HasPrefix(pointer, part+"/")
}

// A name that only a local engine has comes with the composition that gives a resource one,
// also where that is what applies once a word is taken out.
func TestNamesOfALocalEngine(t *testing.T) {
	const file = "name: s\nentries: {api: {uses: [files, key]}}\nsecrets: {key: {from: env, name: AWS_ACCESS_KEY_ID}}\n"
	const waits, goes = "one setting name", "remove"
	for _, c := range []struct {
		name, rest string
		waits      []string // the findings whose offer waits, of those about by-id
		goes       []string
	}{
		{"the defaults of two targets", "resources: {files: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id}, prod: {runtime: docker-compose, default_composition: by-id, composition: {files: cloud-managed}}}\n",
			[]string{"/targets/dev/default_composition"}, []string{"/targets/prod/default_composition"}},
		{"what the resource states", "resources: {files: {type: bucket, composition: by-id}}\ntargets: {dev: {runtime: docker-compose}}\n", []string{"/resources/files/composition"}, nil},
		{"what a target states", "resources: {files: {type: bucket, composition: cloud-managed}, more: {type: bucket, composition: by-id}}\ntargets: {dev: {runtime: docker-compose, composition: {files: by-id}}}\n",
			nil, []string{"/targets/dev/composition/files", "/resources/more/composition"}},
		{"what a target states over a local default", "resources: {files: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, composition: {files: {mode: by-id, variant: minio}}}}\n", []string{"/targets/dev/composition/files/mode"}, nil},
		{"both, of which one is not enough", "resources: {files: {type: bucket, composition: by-id}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id}}\n", []string{"/targets/dev/default_composition"}, nil},
		{"what a target states, and its default after that", "resources: {files: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id, composition: {files: by-id}}}\n", []string{"/targets/dev/default_composition"}, nil},
	} {
		s := checked(t, file+c.rest)
		for i, f := range s.found {
			hint := s.told[i].hint()
			if slices.Contains(c.waits, f.exact()) && (len(s.told[i].offers) > 0 || !strings.Contains(hint, waits)) ||
				slices.Contains(c.goes, f.exact()) && (len(s.told[i].offers) != 1 || !strings.HasPrefix(hint, goes)) {
				t.Errorf("%s: %s: %s", c.name, f.exact(), hint)
			}
		}
		if len(c.waits)+len(c.goes) > len(s.found) {
			t.Errorf("%s: %q", c.name, labels(s.found))
		}
		if twice := twiceIn(oneEnd(t, c.name, file+c.rest, 0).f); len(twice) > 0 {
			t.Errorf("%s: %v", c.name, twice)
		}
	}
	// Where the one target with such a default says otherwise for it, no offer brings the name.
	s := checked(t, "entries: {api: {uses: [files, key]}}\nsecrets: {key: {from: env, path: AWS_ACCESS_KEY_ID}}\nresources: {files: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id, composition: {files: cloud-managed}}}\n")
	wants(t, told(t, s, "secret-path-environment renamed /secrets/key/path"), "a name that nothing brings", 1, []string{"rename"}, nil)
}
