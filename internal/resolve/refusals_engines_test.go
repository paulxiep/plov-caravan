package resolve

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

const (
	bothUseA    = "entries: {api: {uses: [a, b]}, web: {uses: [a, c]}}\n"
	threeQueues = "resources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}, c: {type: queue}}\n"
	passing     = onCompose + ", creds_passthrough: true, region: r, backend: {bucket: b, lock_table: l}"
)

// The fixes for two engines in one process, each followed to its end: none leaves the
// conflict, none moves it to another entry, and none leads back to where it began.
func TestEnginesOfOneProcess(t *testing.T) {
	for _, c := range []struct {
		name, text string
		fixes      int // for all findings together
	}{
		{"a shared queue that the target states", bothUseA + threeQueues + onOne(onCompose+", composition: {a: {variant: redis-streams}}"), 1},
		{"a shared queue", bothUseA + threeQueues + onOne(onCompose), 1},
		{"a shared queue beside a managed one", bothUseA + strings.Replace(threeQueues, "variant: rabbitmq", "composition: cloud-managed", 1) + onOne(onCompose), 1},
		{"the same, with both entries in conflict", bothUseA + strings.Replace(threeQueues, "c: {type: queue}", "c: {type: queue, composition: cloud-managed}", 1) + onOne(onCompose), 2},
		{"three entries in a row", "entries: {api: {uses: [a, b]}, web: {uses: [a, c]}, job: {uses: [b, d]}}\n" +
			"resources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}, c: {type: queue}, d: {type: queue, variant: rabbitmq}}\n" + onOne(onCompose), 0},
		{"two entries in conflict, of which one uses all of the other", "entries: {api: {uses: [a, b]}, web: {uses: [a, b, c, d]}}\nresources: {a: {type: queue}, b: {type: queue, composition: cloud-managed}, c: {type: queue}, d: {type: queue, composition: cloud-managed}}\n" + onOne(onCompose), 2},
		{"buckets", bothUseA + "resources: {a: {type: bucket}, b: {type: bucket, composition: cloud-managed}, c: {type: bucket}}\n" + onOne(onCompose), 1},
		{"the other entry uses no second queue", strings.Replace(bothUseA, "[a, c]", "[a]", 1) + threeQueues + onOne(onCompose), 2},
		{"the other entry uses none of them", strings.Replace(bothUseA, "[a, c]", "[c]", 1) + threeQueues + onOne(onCompose), 2},
		{"the other entry uses both", strings.Replace(bothUseA, "[a, c]", "[a, b]", 1) + threeQueues + onOne(onCompose), 4},
		{"the other entry is not on the target", bothUseA + threeQueues + onOne(onCompose+", entries: {api: container}"), 2},
		{"the other entry serves a wagon alone", "entries: {api: {uses: [a, b]}, web: {language: rust, uses: [a, c]}}\nseams: {W: {provider: web, callers: []}}\n" + threeQueues +
			onOne(onCompose+", entries: {api: container}, seams: {W: container}"), 1},
		{"a managed queue whose override has the other engine", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue}, b: {type: queue}}\n" +
			onOne(onCompose+", composition: {a: {mode: cloud-managed, variant: rabbitmq}}"), 2},
		{"a managed queue whose override has the same engine", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue, variant: rabbitmq}, b: {type: queue}}\n" +
			onOne(onCompose+", composition: {a: {mode: cloud-managed, variant: redis-streams}}"), 2},
		{"a managed queue whose own engine is the other", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue, variant: rabbitmq, composition: cloud-managed}, b: {type: queue}}\n" + onOne(onCompose), 2},
		{"a managed queue with no override", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue, composition: cloud-managed}, b: {type: queue}}\n" + onOne(onCompose), 2},
		{"the last that credentials are passed for", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue, composition: cloud-managed}, b: {type: queue}}\n" + onOne(passing), 1},
		{"one of two that credentials are passed for", "entries: {api: {uses: [a, b]}}\nresources: {a: {type: queue, composition: cloud-managed}, b: {type: queue}, c: {type: bucket, composition: cloud-managed}}\n" + onOne(passing), 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			from := startOf(t, head+c.text, Inputs{Compose: composeFor(loaded(t, head+c.text))})
			offered, conflicts := 0, conflicted(from.found)
			if len(conflicts) == 0 {
				t.Fatal("there is no conflict")
			}
			for _, f := range from.found {
				if f.Code != diag.TargetSelectorConflict {
					continue
				}
				offered += len(f.Fixes)
				if none := "would leave another process of the target with two"; strings.Contains(f.Diagnostic.Hint, none) != (len(f.Fixes) == 0) {
					t.Errorf("the hint is %s", f.Diagnostic.Hint)
				}
				for _, fix := range f.Fixes {
					if err := from.follow(t, f, fix, nil); err != nil {
						t.Errorf("%+v: %v", fix.Edits, err)
						continue
					}
					if _, err := from.chained(t, f, fix); err != nil {
						t.Errorf("%+v: %v", fix.Edits, err)
					}
					next, err := from.made(t, fix)
					if err != nil {
						t.Fatal(err)
					}
					left := conflicted(next.found)
					if len(left) >= len(conflicts) || slices.ContainsFunc(left, func(id string) bool { return !slices.Contains(conflicts, id) }) {
						t.Errorf("%+v: in conflict were %v and are %v", fix.Edits, conflicts, left)
					}
					if slices.ContainsFunc(next.found, func(g Finding) bool { return g.Code == diag.DefinitionPassthroughInvalid }) {
						t.Errorf("%+v: credentials are passed for nothing", fix.Edits)
					}
				}
			}
			if offered != c.fixes {
				t.Errorf("%d fixes, and not %d: %s", offered, c.fixes, from.result.Diagnostics.Text())
			}
		})
	}
}

// Where no change is offered, the hint says what each of them would do, and no more than that.
func TestWhyNoEngineIsOffered(t *testing.T) {
	const splits, unpassed = "would leave another process of the target with two", `"creds_passthrough" would have nothing to pass credentials for`
	const managed = "resources: {a: {type: queue}, b: {type: queue, composition: cloud-managed}, c: {type: queue}}\n"
	for _, c := range []struct {
		name, text string
		says       []string
	}{
		{"one change for each reason", bothUseA + managed + onOne(passing), []string{splits, unpassed}},
		{"the same with another managed resource", bothUseA + strings.Replace(managed, "c: {type: queue}", "c: {type: queue}, d: {type: bucket, composition: cloud-managed}", 1) + onOne(passing), nil},
		{"both for the first reason", "entries: {api: {uses: [a, b]}, web: {uses: [a, c]}, job: {uses: [b, d]}}\n" +
			"resources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}, c: {type: queue}, d: {type: queue, variant: rabbitmq}}\n" + onOne(passing+", composition: {}"), []string{splits}},
		{"too many to change, and the second reason", "entries: {api: {uses: [a, b, c, d, e, f, g]}}\nresources: {g: {type: queue, composition: cloud-managed}, a: {type: queue}, b: {type: queue}, c: {type: queue}, d: {type: queue}, e: {type: queue}, f: {type: queue}}\n" + onOne(passing), []string{unpassed}},
	} {
		d := loaded(t, head+c.text)
		looked := false
		for _, f := range Check(d, Inputs{Compose: composeFor(d)}, EveryTarget()).Findings {
			if f.Code != diag.TargetSelectorConflict || f.Subject.ID != "api" {
				continue
			}
			looked = true
			if (len(f.Fixes) == 0) != (len(c.says) > 0) {
				t.Errorf("%s: %d fixes", c.name, len(f.Fixes))
			}
			for _, why := range []string{splits, unpassed} {
				if strings.Contains(f.Diagnostic.Hint, why) != slices.Contains(c.says, why) {
					t.Errorf("%s: %s", c.name, f.Diagnostic.Hint)
				}
			}
		}
		if !looked {
			t.Errorf("%s: api has no conflict", c.name)
		}
	}
}

// conflicted returns the entries that are in conflict, each with its type.
func conflicted(found []Finding) []string {
	var out []string
	for _, f := range found {
		if f.Code == diag.TargetSelectorConflict {
			out = append(out, f.Target+" "+f.Subject.ID+" "+f.Subject.Part)
		}
	}
	return out
}

// What a hint says of the compose file for a wagon in a container: on a target that builds it
// from there and not on another one, and a file that is not there is no service that is not.
func TestServiceOfAWagonInAContainer(t *testing.T) {
	const noService, noFile = `is built from the service of its provider in the compose file, which is not there`, `needs a compose file, and there is none`
	wagon := func(target string) string {
		return head + "entries: {api: {path: app, language: rust}, web: {path: app, language: go}}\nseams: {W: {provider: api, callers: [web]}}\n" + onOne(target)
	}
	const web, both = "services: {web: {image: x}}\n", "services: {web: {image: x}, api: {image: y}}\n"
	onCloudWith := func(placement string) string {
		return onAWS + ", entries: {web: container}, seams: {W: " + placement + "}"
	}
	for _, c := range []struct{ name, text, compose, says string }{
		{"external on aws", wagon(onCloudWith("external")), web, ""},
		{"a function on aws", wagon(onCloudWith("function")), web, ""},
		{"external on aws, with no file", wagon(onAWS + ", entries: {web: external}, seams: {W: external}"), "", noFile},
		{"external on docker-compose", wagon(onCompose + ", entries: {web: container}, seams: {W: external}"), web, noService},
		{"external on docker-compose, with the service", wagon(onCompose + ", entries: {web: container}, seams: {W: external}"), both, ""},
		{"external on docker-compose, with no file", wagon(onCompose + ", entries: {web: container}, seams: {W: external}"), "", noFile},
	} {
		in := Inputs{}
		if c.compose != "" {
			in = inputCase{compose: c.compose}.inputs()
		}
		from, looked := startOf(t, c.text, in), false
		for _, f := range from.found {
			for _, fix := range f.Fixes {
				if f.Subject.Kind != OfWagon || fix.Edits[0].Value != "container" {
					continue
				}
				looked = true
				for _, text := range []string{noService, noFile} {
					if strings.Contains(f.Diagnostic.Hint, text) != (text == c.says) {
						t.Errorf("%s: %s", c.name, f.Diagnostic.Hint)
					}
				}
				if err := from.follow(t, f, fix, nil); err != nil {
					t.Errorf("%s: %v", c.name, err)
				}
			}
		}
		if !looked {
			t.Errorf("%s: no container is offered: %s", c.name, from.result.Diagnostics.Text())
		}
	}
}

// An effect on every target has to show on each that has what it is about. One that lacks it
// has nothing to show, and one with no result says nothing of the others.
func TestEffectOnEachTargetThatHasIt(t *testing.T) {
	const entry = "entries: {api: {path: app, language: rust, uses: [s], triggers: [{queue: {from: q, batch: 4}}]}, web: {path: web}}\nresources: {q: {type: queue}}\nsecrets: {s: {from: store, id: x}}\n"
	const wagon = "entries: {api: {path: app, language: rust, uses: [s]}, web: {path: web, language: go}, far: {}}\nseams: {W: {provider: api, interface: i, callers: [web]}}\nsecrets: {s: {}}\n"
	const stays = "entries: {api: {path: app, language: rust, uses: [s]}, near: {path: app, language: go}, far: {path: far, language: go}}\nseams: {W: {provider: api, interface: i, callers: [near, far]}}\nsecrets: {s: {}}\n"
	plain := func(more string) string { return "{" + onCompose + more + "}" }
	cloud := func(more string) string { return "{" + onAWS + more + "}" }
	for _, c := range []struct {
		name, text  string
		one, two    string // the targets
		code        diag.Code
		changes     [2]int // how many things the fix has to change on each of them
		third, hint string
	}{
		{name: "messages, on two", text: entry, one: plain(""), two: plain(""), code: diag.TargetQueueBatch, changes: [2]int{1, 1}, hint: "on every target that has the entry"},
		{name: "messages, where the second has no such entry", text: entry, one: plain(""), two: plain(", entries: {web: container}"), code: diag.TargetQueueBatch, changes: [2]int{1, 0}},
		{name: "messages, with a target that has no result", text: entry, one: plain(""), two: plain(""), third: "{runtime: aws, region: r, backend: {bucket: b, lock_table: l}, composition: {q: oss-local}}", code: diag.TargetQueueBatch, changes: [2]int{1, 1}},
		{name: "a secret of a store", text: entry, one: plain(""), two: plain(""), code: diag.TargetSecretStore, changes: [2]int{1, 1}},
		{name: "a secret taken out", text: entry, one: plain(""), two: cloud(", default_composition: cloud-managed"), code: diag.TargetSecretNotDelivered, changes: [2]int{2, 2}},
		{name: "callers taken out", text: wagon, one: plain(", seams: {W: container}"), two: cloud(", entries: {api: container, web: container}, seams: {W: container}"), code: diag.TargetAcrossCodeSets, changes: [2]int{4, 4}},
		// The caller that stays finds the wagon at another address, where the other one never was.
		{name: "a caller that stays, a container", text: stays, one: plain(", seams: {W: container}"), two: cloud(", entries: {api: container, near: container}, seams: {W: container}"), code: diag.TargetAcrossCodeSets, changes: [2]int{5, 3}},
		{name: "a caller that stays, a function", text: stays, one: plain(", seams: {W: container}"), two: cloud(", entries: {api: container, near: container}, seams: {W: function}"), code: diag.TargetAcrossCodeSets, changes: [2]int{5, 3}},
		{name: "a caller that stays, someone else's", text: stays, one: plain(", seams: {W: container}"), two: cloud(", entries: {api: container, near: container}, seams: {W: external}"), code: diag.TargetAcrossCodeSets, changes: [2]int{5, 3}},
		{name: "no caller on the second", text: stays, one: plain(", seams: {W: container}"), two: cloud(", entries: {api: container}, seams: {W: container}"), code: diag.TargetAcrossCodeSets, changes: [2]int{5, 2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := head + c.text + "targets:\n  one: " + c.one + "\n  two: " + c.two + "\n"
			if c.third != "" {
				text += "  third: " + c.third + "\n"
			}
			from := startOf(t, text, Inputs{Compose: composeFor(loaded(t, text))})
			i := slices.IndexFunc(from.found, func(f Finding) bool { return f.Code == c.code && f.Target == "one" && len(f.Fixes) > 0 })
			if i < 0 {
				t.Fatalf("not found: %s", from.result.Diagnostics.Text())
			}
			about := from.found[i]
			fix := about.Fixes[0]
			next, err := from.made(t, fix)
			if err != nil {
				t.Fatal(err)
			}
			if c.hint != "" && !strings.Contains(about.Diagnostic.Hint, c.hint) {
				t.Errorf("the hint is %s", about.Diagnostic.Hint)
			}
			facts := change{from.facts, next.facts}
			if unsaid, unseen := fix.compared(about, from.result.built, changesOf(from.result, next.result), facts); len(unsaid)+len(unseen) > 0 {
				t.Fatalf("unsaid %v, unseen %+v", unsaid, unseen)
			}
			// Without any one of the changes, on either target, an effect is missed.
			for i, target := range []string{"one", "two"} {
				changes := changesOf(from.result, next.result)
				all, compared := changes[target]
				if !compared || len(all) != c.changes[i] {
					t.Fatalf("on %s there are %v, and not %d: lacks %v", target, all, c.changes[i], from.result.lacks[target])
				}
				for j, without := range all {
					changes[target] = slices.Delete(slices.Clone(all), j, j+1)
					if _, unseen := fix.compared(about, from.result.built, changes, facts); len(unseen) == 0 {
						t.Errorf("%+v is not missed on %s", without, target)
					}
				}
			}
		})
	}
}
