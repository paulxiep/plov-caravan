package fate

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// What is withheld for a name that comes twice rests on the file as it is, and on the entries
// that a question can reach.

const (
	onFargate   = "runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l, key: k, region: r}, aws_profile: ''"
	apiDeployed = "targets: {prod: {" + onFargate + ", entries: {api: container}}}\n"
	addToUses   = `add "jobs" to "uses"`
)

func runtimeFinding(target string) string {
	return "runtime-fargate value-renamed /targets/" + target + "/runtime"
}

// An answer that has nothing to do with a doubled name does not take the word about it away.
func TestRuntimeTellsOfANameAfterAnAnswer(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [jobs, queue-url]}}\nresources: {jobs: {type: queue}}\nsecrets: {queue-url: {from: vault}}\n" + apiDeployed
	d := decision{runtimeFinding("prod"), 0, []string{nameTwice, `the entry "api"`, `the resource "jobs"`, `the secret "queue-url"`}, []string{`write "aws"`}}
	s := ruledSo(t, "before the answer", text, d)
	saysAlike(t, "before the answer", text, decision{d.finding, 0, []string{nameTwice, "a resource", "a secret"}, d.never})
	for number := range 2 {
		way, _ := s.toTheEnd(t, number)
		last := way[len(way)-1]
		wants(t, told(t, last, d.finding), "after the answer", d.offers, d.says, d.never)
	}
	followedSafely(t, "the answer", text)
	apart := strings.Replace(text, "{from: vault}", "{from: env, name: OTHER}", 1)
	ruledSo(t, "with another name", apart, decision{d.finding, 1, []string{`write "aws"`}, []string{nameTwice}})
}

// A target is held for the entries that it runs, and for no other one.
func TestRuntimeOfATargetThatDoesNotRunTheEntry(t *testing.T) {
	const things = "resources: {b: {type: cache}}\nsecrets: {redis-url: {from: env}}\n"
	goes := func(target string) decision {
		return decision{runtimeFinding(target), 1, []string{`write "aws"`}, []string{nameTwice, "the entry"}}
	}
	stays := func(target string) decision {
		return decision{runtimeFinding(target), 0, []string{nameTwice, `the entry "web"`, `the resource "b"`, `the secret "redis-url"`}, []string{`"api"`, `write "aws"`}}
	}
	const entries = "name: s\nentries: {api: {uses: [redis-url]}, web: {uses: [b, redis-url]}}\n"
	for name, c := range map[string]struct {
		text string
		all  []decision
	}{
		"one target": {entries + things + strings.ReplaceAll(apiDeployed, "prod", "dev"), []decision{goes("dev")}},
		"two targets": {entries + things + "targets: {dev: {" + onFargate + ", entries: {api: container}}, prod: {" + onFargate + ", entries: {web: container}}}\n",
			[]decision{goes("dev"), stays("prod")}},
		"elsewhere": {entries + things + "targets: {dev: {" + onFargate + ", entries: {api: container, web: external}}, prod: {" + onFargate + "}}\n",
			[]decision{goes("dev"), stays("prod")}}, // without a map a target runs every entry
	} {
		if ruledAnyway(t, name, c.text, c.all...); name != "elsewhere" && formerPlan(c.text) == nil { // which refused a target without a map
			t.Errorf("%s: the old parser refuses the file", name)
		}
		for number := range 2 {
			if ends := everyEnd(t, c.text, number); len(ends) != 1 {
				t.Errorf("%s: %q", name, ends)
			}
		}
	}
	// Each target names its own entries where both have a name twice.
	both := ruledSo(t, "a name of each", "name: s\nentries: {api: {uses: [a, a-url]}, web: {uses: [b, redis-url]}}\nresources: {a: {type: cache, settings: {url: A_URL}}, b: {type: cache, settings: {url: REDIS_URL}}}\nsecrets: {a-url: {from: env}, redis-url: {from: env}}\n"+
		"targets: {dev: {"+onFargate+", entries: {api: container}}, prod: {"+onFargate+", entries: {web: container}}}\n", stays("prod"))
	wants(t, told(t, both, runtimeFinding("dev")), "a name of each", 0, []string{nameTwice, `the entry "api"`, `the resource "a"`, `the secret "a-url"`}, []string{`"web"`, `"b"`, `"redis-url"`})
}

// To name the queue of a trigger in "uses" gives its name like any other offer that brings
// something does, though the entry has the queue already.
func TestUseOfAQueueWhoseNameIsTaken(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [queue-url], triggers: [{queue: {from: jobs}}]}, web: {}}\nresources: {jobs: {type: queue}}\nsecrets: {queue-url: {from: env}}\nseams: {X: {impl: x, uses: [jobs]}}\n"
	const use = "wagon-uses dropped /seams/X/uses"
	followedSafely(t, "the provider is asked for", text+apiDeployed)
	last, _ := checked(t, text+apiDeployed).oneByOne(t, 0, false)
	wants(t, told(t, last, runtimeFinding("prod")), "at the end", 0, []string{nameTwice, `the resource "jobs"`, `the secret "queue-url"`}, nil)

	known := strings.Replace(text, "impl: x", "impl: x, provider: api", 1) + apiPlaced
	held := decision{use, 0, []string{hasAnOwner + ` the secret "queue-url"`, `the resource "jobs"`}, []string{addToUses}}
	ruledSo(t, "the name is taken", known, held)
	ruledSo(t, "the name is free", strings.Replace(known, "{from: env}", "{from: env, name: OTHER}", 1), decision{use, 1, []string{addToUses}, []string{hasAnOwner}})
	// Where the other one is to leave the name, the two are for the author.
	ruledSo(t, "the name is to be free", strings.Replace(known, "queue-url: {from: env}", "queue-url: {from: env, path: OTHER}", 1), decision{use, 0, []string{inOneGo}, []string{addToUses, hasAnOwner}})
	// The queue in its trigger and in "uses" is one source.
	ruledSo(t, "the queue alone", strings.Replace(known, "uses: [queue-url]", "uses: []", 1), decision{use, 1, []string{addToUses}, []string{hasAnOwner, nameTwice}})
}

// A question holds the names of the entries that can get what the answer brings.
func TestQuestionOfAnotherEntry(t *testing.T) {
	const queue = "name: s\nentries: {api: {uses: [KEYS]}, web: {uses: [MORE], triggers: [{queue: {from: c}}]}}\nresources: {c: {type: cache}, jobs: {type: queue}}\nsecrets: {key: {from: env, path: QUEUE_URL}}\n" + twoPlaced
	const wagon = "name: s\nentries: {api: {uses: [KEYS]}, web: {path: w, uses: [MORE]}, job: {path: WHERE}}\nresources: {c: {type: cache}}\nsecrets: {key: {from: env, path: REDIS_URL}}\nseams: {W: {impl: x, WAGON, uses: [c]}}\n" + twoPlaced
	file := func(text, api, web, where, wagon string) string {
		return strings.NewReplacer("KEYS", api, "MORE", web, "WHERE", where, "WAGON", wagon).Replace(text)
	}
	waits := func(by string) decision {
		return decision{pathOf("key"), 0, []string{"what to do here depends on " + by}, []string{`rename "path"`}}
	}
	for _, c := range []struct {
		name, text string
		decision   decision
	}{
		{"the trigger is of another entry", file(queue, "key", "", "", ""), offered("key")},
		{"the trigger is of this entry", file(queue, "", "key", "", ""), waits(fromOfATrigger)},
		{"both use it", file(queue, "key", "key", "", ""), waits(fromOfATrigger)},
		{"the path is that of two others", file(wagon, "key", "", "w", "path: w"), offered("key")},
		{"the path is that of this entry and another", file(wagon, "", "key", "w", "path: w"), waits(usesOfAWagon)},
		{"no entry has the path", file(wagon, "key", "", "j", "path: x"), waits(usesOfAWagon)},
		{"the wagon says nothing of an entry", file(wagon, "key", "", "j", "callers: []"), waits(usesOfAWagon)},
	} {
		ruledSo(t, c.name, c.text, c.decision)
		saysAlike(t, c.name, c.text, c.decision)
		if c.name == "the path is that of two others" {
			continue // the answer is one of the two, below
		}
		for number := range 2 {
			if ends := everyEnd(t, c.text, number); len(ends) != 1 {
				t.Errorf("%s: answer %d: %d ends:\n%s", c.name, number, len(ends), strings.Join(ends, "\n"))
			}
		}
	}
}

// One trigger gets one queue, so that the old name of one is not held by another one that the
// author could name instead.
func TestQueueBesideAnotherThatCouldBeNamed(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [jobs]}, web: {triggers: [TRIGGERS]}}\nresources: {c: {type: cache}, d: {type: bucket}, jobs: {type: queue}, more: {type: queue}}\n" + twoPlaced
	one := strings.Replace(text, "TRIGGERS", "{queue: {from: c}}", 1)
	ruledSo(t, "one trigger", one, decision{typeNameOf("jobs"), 1, []string{`"url" as "QUEUE_URL"`}, []string{"depends on"}})
	two := strings.Replace(text, "TRIGGERS", "{queue: {from: c}}, {queue: {from: d}}", 1)
	ruledSo(t, "two triggers", two, decision{typeNameOf("jobs"), 0, []string{"what to do here depends on " + fromOfATrigger}, []string{`as "QUEUE_URL"`}})
	for name, text := range map[string]string{"one trigger": one, "two triggers": two} {
		for number := range 2 {
			if ends := everyEnd(t, text, number); len(ends) != 1 {
				t.Errorf("%s: answer %d: %q", name, number, ends)
			}
		}
	}
}

// A target waits for the queue that an entry of its own asks for, where one could give the
// entry a name that it has.
func TestRuntimeWaitsForAQueue(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [queue-url], triggers: [{queue: {from: c}}]}, web: {}}\nresources: {c: {type: cache}, jobs: {type: queue}}\nsecrets: {queue-url: {from: env}}\n"
	waits := decision{runtimeFinding("prod"), 0, []string{"what to do here depends on " + fromOfATrigger}, []string{`write "aws"`, nameTwice}}
	goes := decision{runtimeFinding("prod"), 1, []string{`write "aws"`}, []string{"depends on", nameTwice}}
	for _, c := range []struct {
		name, text string
		decision   decision
	}{
		{"the queue would have the name", text + apiDeployed, waits},
		{"another name", strings.Replace(text, "{from: env}", "{from: env, name: OTHER}", 1) + apiDeployed, goes},
		{"another entry asks", text + strings.Replace(apiDeployed, "api:", "web:", 1), goes},
	} {
		ruledSo(t, c.name, c.text, c.decision)
		for number := range 2 {
			if ends := everyEnd(t, c.text, number); len(ends) != 1 {
				t.Errorf("%s: answer %d: %q", c.name, number, ends)
			}
		}
	}
}

// The finding of a wagon asks for one of the entries with its path. With each of them as the
// answer, before the rename or after it, the file is one.
func TestAnswerOfTheEntriesOfAPath(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key]}, web: {path: w}, job: {path: w}}\nresources: {c: {type: cache}}\nsecrets: {key: {from: env, path: REDIS_URL}}\nseams: {W: {path: w, uses: [c]}}\n" + twoPlaced
	s := checked(t, text)
	wants(t, told(t, s, "wagon-path dropped /seams/W/path"), "the wagon", 1, []string{`"job"`, `"web"`}, []string{`"api"`})
	for _, entry := range []string{"job", "web"} {
		answer := []edit.Edit{remove("/seams/W/path"), set("/seams/W/provider", entry), set("/seams/W/callers", []any{"job", "web"})}
		rename := []edit.Edit{remove("/secrets/key/path"), set("/secrets/key/name", "REDIS_URL")}
		one, _ := s.next(t, answer).next(t, rename).oneByOne(t, 0, false)
		other, _ := s.next(t, rename).next(t, answer).oneByOne(t, 0, false)
		wants(t, told(t, s.next(t, answer), pathOf("key")), entry, 1, []string{`rename "path"`}, nil)
		if where := differ(one.tree, other.tree); where != "" || len(twiceIn(one.f)) > 0 {
			t.Errorf("%s: the ends differ in %q, twice %v", entry, where, twiceIn(one.f))
		}
	}
}

// Whether the author answers first or follows the other offers first, the file is one once
// what cannot be read is corrected. Nothing is offered that the correction could refuse.
func TestAnswerThatCannotBeRead(t *testing.T) {
	for _, c := range []struct{ name, text, answer, value, correct, unread string }{
		{"a queue", "name: s\nentries: {api: {uses: [key], triggers: [{queue: {from: c}}]}, web: {uses: [c]}}\nresources: {c: {type: cache}, jobs: {type: queue, settings: 5}}\nsecrets: {key: {from: env, path: QUEUE_URL}}\n" + twoPlaced,
			"/entries/api/triggers/0/queue/from", "jobs", "/resources/jobs/settings", `the resource "jobs" `},
		{"what a wagon uses", "name: s\nentries: {api: {uses: [key]}, web: {}}\nresources: {c: {type: cache, settings: 5}}\nsecrets: {key: {from: env, path: REDIS_URL}}\nseams: {W: {impl: x, uses: [c]}}\n" + twoPlaced,
			"/seams/W/provider", "api", "/resources/c/settings", `the resource "c" `},
	} {
		waits := decision{pathOf("key"), 0, []string{c.unread + unreadHint}, []string{`rename "path"`}}
		s := ruledSo(t, c.name, c.text, waits)
		saysAlike(t, c.name, c.text, waits)
		steps := [][]edit.Edit{{set(c.answer, c.value)}, {remove(c.correct)}}
		var ends []string
		for _, order := range [][]int{{0, 1}, {1, 0}} {
			for _, followed := range []bool{false, true} { // whether all that is shown is followed between them
				now := s
				for _, k := range order {
					if followed {
						for _, other := range now.choices(t, 0) {
							if !slices.ContainsFunc(other.edits, func(e edit.Edit) bool { return e.Pointer == c.answer }) {
								now = now.next(t, other.edits)
								break
							}
						}
					}
					now = now.next(t, steps[k])
					if k == 0 && order[0] == 0 {
						wants(t, told(t, now, pathOf("key")), c.name+", answered", 0, waits.says, waits.never)
					}
				}
				way, _ := now.toTheEnd(t, 0)
				last := way[len(way)-1]
				if end := textOfTree(t, inValue(last.tree)); !slices.Contains(ends, end) {
					ends = append(ends, end)
				}
				if twice := twiceIn(last.f); len(twice) > 0 {
					t.Errorf("%s: twice are %v", c.name, twice)
				}
			}
		}
		if len(ends) != 1 {
			t.Errorf("%s: the ends are\n%s", c.name, strings.Join(ends, "\n"))
		}
	}
}

// A new key that has the same value as the old one, which it does not take, is not kept.
func TestSameValueThatIsRefused(t *testing.T) {
	const database, cache = "resources: {d: {type: db.sql, dbname: VALUE, database: VALUE}}\n", "resources: {d: {type: cache, kind: VALUE, variant: VALUE}}\n"
	for _, c := range []struct{ name, uses, rest, value, fine, pointer, to string }{
		{"name", "key", "secrets: {key: {from: env, name: VALUE, path: VALUE}}\n", "''", "FINE", "/secrets/key/path", "name"},
		{"name", "key", "secrets: {key: {from: env, name: VALUE, path: VALUE}}\n", "bad name", "FINE", "/secrets/key/path", "name"},
		{"name", "key", "secrets: {key: {from: env, name: VALUE, path: VALUE}}\n", "lower", "FINE", "/secrets/key/path", "name"},
		{"id", "key", "secrets: {key: {from: store, id: VALUE, path: VALUE}}\n", "''", "fine", "/secrets/key/path", "id"},
		{"database", "d", database, "''", "fine", "/resources/d/dbname", "database"},
		{"variant", "d", cache, "''", "redis", "/resources/d/kind", "variant"},
		{"variant", "d", cache, "nonsense", "redis", "/resources/d/kind", "variant"}, // which the old parser refused
	} {
		name := c.name + " with " + c.value
		text := "name: s\nentries: {api: {uses: [" + c.uses + "]}}\n" + strings.ReplaceAll(c.rest, "VALUE", c.value) + apiPlaced
		s := checked(t, text)
		if c.value != "nonsense" && formerPlan(text) == nil {
			t.Errorf("%s: the old parser refuses the file", name)
		}
		of := func(s step) *counsel {
			for i, f := range s.found {
				if f.exact() == c.pointer {
					return &s.told[i]
				}
			}
			return nil
		}
		got := of(s)
		if got == nil {
			t.Errorf("%s: found are %q", name, labels(s.found))
			continue
		}
		says, never := []string{quote(c.to) + " takes ", "is not that", "write one under " + quote(c.to)}, []string{"is there", "to keep"}
		wants(t, *got, name, 1, says, never)
		wants(t, saying(hintOf(t, text, c.pointer)), name+", with a version", 0, says, never)
		// The author writes one that it takes.
		written := slices.Clone(got.offers[0].edits)
		for i := range written {
			if written[i].Choose {
				written[i] = set(written[i].Pointer, c.fine)
			}
		}
		way, _ := s.next(t, written).toTheEnd(t, 0)
		if last := way[len(way)-1]; of(last) != nil || len(loading(t, last.tree)) > 0 {
			t.Errorf("%s: at the end %q, loading %q", name, labels(last.found), loading(t, last.tree))
		}
		// One that it takes already is kept.
		fine := "name: s\nentries: {api: {uses: [" + c.uses + "]}}\n" + strings.ReplaceAll(c.rest, "VALUE", c.fine) + apiPlaced
		if got := of(checked(t, fine)); got == nil || len(got.offers) != 1 || !strings.Contains(got.hint(), ", since "+quote(c.to)+" is there") {
			t.Errorf("%s: a value that is taken: %+v", c.name, got)
		}
	}
}

// Where a chain of names ends at one that something keeps, each finding of it says so.
func TestChainThatEndsAtAnOwner(t *testing.T) {
	const ends, more = "keeps, so decide", "more changes depend on these"
	const file = "name: s\nentries: {api: {uses: [USED]}}\nsecrets: {SECRETS}\n" + apiPlaced
	text := func(used, secrets string) string {
		return strings.NewReplacer("USED", used, "SECRETS", secrets).Replace(file)
	}
	before := func(id, end string) decision {
		return decision{pathOf(id), 0, []string{inOneGo, end + " " + ends}, []string{hasAnOwner, twoAsk, more}}
	}
	const owner = `the secret "c"`
	two := text("a, b, c", "a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env, name: C}")
	ruledSo(t, "two links", two, before("a", owner), ownedBy("b", owner))
	saysAlike(t, "two links", two, before("a", "a secret"), ownedBy("b", owner))
	followedSafely(t, "two links", two)
	three := text("a, b, c, d", "a: {from: env, path: B}, b: {from: env, path: D}, d: {from: env, path: C}, c: {from: env, name: C}")
	ruledSo(t, "three links", three, before("a", owner), before("b", owner), ownedBy("d", owner))
	// The owner can be in an entry of its own with the last link.
	apart := strings.Replace(text("a, b", "a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env, name: C}"), "}}\n", "}, web: {uses: [b, c]}}\n", 1)
	ruledSo(t, "the owner is with another entry", apart, before("a", owner), ownedBy("b", owner))

	for name, secrets := range map[string]string{
		"a ring":              "a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env, path: A}",
		"a name that is free": "a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env, path: FREE}",
	} {
		s := checked(t, text("a, b, c", secrets))
		for _, id := range []string{"a", "b"} {
			wants(t, told(t, s, pathOf(id)), name, 0, []string{inOneGo + ", by hand"}, []string{ends, more})
		}
	}
	// However long one is, it names its end.
	long := checked(t, namesInTurn(maxListed+4, 1))
	first, last := told(t, long, pathOf("k1")), told(t, long, pathOf("k5"))
	wants(t, first, "a long chain", 0, []string{inOneGo, ends}, []string{more, hasAnOwner})
	wants(t, last, "the end of a long chain", 0, []string{inOneGo, ends}, []string{more, hasAnOwner})
}
