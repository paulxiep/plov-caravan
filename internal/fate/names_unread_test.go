package fate

import (
	"math/rand"
	"strings"
	"testing"
)

// While an entry gets a thing that says its names in a form that cannot be read, no offer that
// has to do with the names of the entry is made. So the order in which an author goes on
// decides none of them.

// unreadForms are what "settings" of a resource can hold in place of names, of which DETAIL
// is one that its type has.
var unreadForms = []string{"5", "[url]", "text", "true", "{DETAIL: }", "{DETAIL: 7}", "{DETAIL: [x]}", "{DETAIL: {x: y}}"}

// unread makes a small file with a resource whose names cannot be read: one that an entry
// uses, that a wagon brings to an entry, known or not, or that a trigger may get, beside
// things that meet it, and with a target that provides it by its default or for itself.
func (m maker) unread() string {
	kind := m.word("bucket", "bucket", "cache", "queue", "db.sql, database: x")
	detail := map[string]string{"bucket": m.word("bucket", "access_key_id", "secret_access_key")}[kind]
	if detail == "" {
		detail = "url"
	}
	form := strings.ReplaceAll(m.word(unreadForms...), "DETAIL", detail)
	settings, override := ", settings: "+form, m.word("", "", "by-id", "{mode: by-id}", "cloud-managed")
	if m.chance(0.15) { // on what a target says of it, in place of a composition
		settings, override = "", m.word(form, "{mode: "+m.word("5", "[x]", "''", "")+"}")
	}
	some := func(p float64, text string) string {
		if m.chance(p) {
			return text
		}
		return ""
	}
	composition := some(0.3, ", composition: "+m.word("by-id", "cloud-managed", "oss-local"))
	target := some(0.5, ", default_composition: "+m.word("by-id", "by-id", "cloud-managed")) + some(0.4, ", entries: {"+m.word("web: container", "api: container", "api: lambda", "web: batch, api: container")+"}")
	if override != "" {
		target += ", composition: {f: " + override + some(0.3, ", two: by-id") + "}"
	}
	return "name: s\nentries: {api: {path: a, uses: [" + m.word("", "f", "key", "f, key", "two", "two, key") + "]" + some(0.3, ", triggers: [{queue: {from: "+m.word("c", "f")+"}}]") + "}, web: {path: " + m.word("a", "b") + some(0.4, ", uses: ["+m.word("two", "key", "f")+"]") + "}}\n" +
		"resources: {f: {type: " + kind + settings + composition + "}, two: {type: " + m.word(kind, "cache", "db.sql, database: x") + some(0.3, ", settings: {url: "+m.word("MINE", "DATABASE_URL")+"}") + "}, c: {type: cache}}\n" +
		"secrets: {key: {from: " + m.word("env", "env", "vault") + some(0.6, ", path: "+m.word("MINE", "DATABASE_URL", "AWS_ACCESS_KEY_ID", "S3_BUCKET", "''")) + some(0.3, ", name: "+m.word("MINE", "S3_BUCKET", "''", "7")) + "}, more: {from: env}}\n" +
		"seams: {" + some(0.7, "W: {impl: x"+m.word("", ", path: a", ", path: b", ", provider: api")+", uses: ["+m.word("f", "f", "f, key", "two")+"]}, ") + some(0.4, "X: {impl: x"+m.word("", ", path: a", ", provider: web")+", uses: ["+m.word("key", "two", "more")+"]}") + "}\n" +
		"targets: {dev: {runtime: docker-compose" + target + "}" + some(0.3, ", prod: {runtime: docker-compose"+some(0.5, ", default_composition: by-id")+"}") + "}\n"
}

// TestAnyOrderWithNamesUnread searches those files for two orders that end differently, one
// offer at a time and report by report.
func TestAnyOrderWithNamesUnread(t *testing.T) {
	t.Parallel() // after the tests that measure
	const files, seed = 3 * filesInAnyOrder, 41
	var o orders
	var w wrongs
	m, r := maker{rand.New(rand.NewSource(seed))}, rand.New(rand.NewSource(6))
	made, ofTargets := 0, 0
	for o.files < files && made < 20*files {
		text := m.unread()
		s := checked(t, text)
		// The old parser refuses any such word of a target, and then the author comes here first.
		if s.f.provided().over["f"].unread {
			ofTargets++
		} else if made++; formerPlan(text) == nil {
			continue
		}
		for _, wrong := range o.search(t, r, s, []int{0, 1, -1 - made}[r.Intn(3)]) {
			w.add(text, "%s", wrong)
		}
	}
	t.Logf("%d files, %d of them for what a target states, the others of %d that were made, %d orders of one report, %d ways of one offer at a time", o.files, ofTargets, made, o.reports, o.ways)
	if o.files < files || ofTargets < files/20 {
		t.Error("too few to show anything")
	}
	w.report(t)
}

const unreadHint = "does not say its setting names in a form that can be read"

func TestUnreadNamesHoldNames(t *testing.T) {
	const end = "name: s\nentries: {api: {uses: [key, f]}, web: {uses: [more]}}\nsecrets: {key: {from: env, path: MINE}, s3: {from: env}, more: {from: env, path: OURS}}\nseams: {W: {impl: x, provider: api, uses: [s3]}}\n" + twoPlaced
	for _, form := range unreadForms {
		for _, kind := range []string{"cache", "bucket"} {
			settings := strings.ReplaceAll(form, "DETAIL", map[string]string{"cache": "url", "bucket": "access_key_id"}[kind])
			s := checked(t, end+"resources: {f: {type: "+kind+", kind: '', settings: "+settings+"}}\n")
			for _, finding := range []string{"secret-path-environment renamed /secrets/key/path", "wagon-uses dropped /seams/W/uses"} {
				wants(t, told(t, s, finding), kind+" "+settings, 0, []string{`the resource "f" ` + unreadHint, "correct it first", "check the definition again"}, nil)
			}
			// An entry that does not get it has its offers.
			wants(t, told(t, s, "secret-path-environment renamed /secrets/more/path"), settings, 1, nil, []string{unreadHint})
			// What has nothing to do with names is offered.
			wants(t, told(t, s, "wagon-impl dropped /seams/W/impl"), settings, 1, nil, []string{unreadHint})
			for i, f := range s.found {
				if f.names != nil && f.names[0] == "f" && len(s.told[i].offers) != 1 {
					t.Errorf("%s: %s", label(f), s.told[i].hint())
				}
			}
		}
	}
	// A resource that no entry gets holds nothing.
	alone := checked(t, strings.ReplaceAll(end, "key, f", "key")+"resources: {f: {type: cache, settings: 5}}\n")
	for _, finding := range []string{"secret-path-environment renamed /secrets/key/path", "wagon-uses dropped /seams/W/uses"} {
		wants(t, told(t, alone, finding), "a resource of no entry", 1, nil, []string{unreadHint})
	}
	// Nor is an entry listed, and what a target states can be no composition.
	const placed = "name: s\nentries: {api: {uses: [f, key]}}\nsecrets: {key: {from: env, path: MINE}}\nresources: {f: {type: bucketSETTINGS}}\ntargets: {dev: {runtime: docker-compose, entries: {api: lambda}, composition: {f: WORD}}}\n"
	const ofTarget = `the target "dev" states a "composition" that is not one of the format`
	for _, c := range []struct{ settings, word, says, never string }{
		{", settings: 5", "by-id", `the resource "f" ` + unreadHint, "target"},
		{"", "5", ofTarget, "resource"}, {"", "{mode: [x]}", ofTarget, "resource"}, {"", "local", ofTarget, "resource"},
	} {
		s := checked(t, strings.NewReplacer("SETTINGS", c.settings, "WORD", c.word).Replace(placed))
		wants(t, told(t, s, "entry-lambda not-carried /targets/dev/entries/api"), "an entry to list", 0, []string{c.says}, nil)
		wants(t, told(t, s, "secret-path-environment renamed /secrets/key/path"), "beside what a target states", 0, []string{c.says}, []string{c.never})
	}
	// Nor does an author write a name, or name a queue, before all names can be read.
	s := checked(t, "name: s\nentries: {api: {uses: [f, key], triggers: [{queue: {from: f}}]}}\nsecrets: {key: {from: env, path: prod/key}}\nresources: {f: {type: cache, settings: 5}}\n"+strings.ReplaceAll(twoPlaced, ", web: container", ""))
	wants(t, told(t, s, "secret-path-environment renamed /secrets/key/path"), "a name to write", 0, []string{unreadHint}, nil)
	wants(t, told(t, s, "queue-from changed /entries/api/triggers/0/queue/from"), "a queue to name", 1, []string{unreadHint, "remove the trigger"}, []string{"name a resource"})
	// A detail that the type does not have gives no name, so nothing hangs on it.
	s = checked(t, end+"resources: {f: {type: cache, settings: {host: 5}}}\n")
	wants(t, told(t, s, "secret-path-environment renamed /secrets/key/path"), "a detail of another type", 1, nil, []string{unreadHint})
}

// What gives a thing a name that can be read is offered, however many have none, and what
// keeps the one that holds nothing is not.
func TestUnreadNamesAreCorrected(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key, two]}, web: {}}\nsecrets: {key: {from: env, name: '', path: MINE}, two: {from: env, name: NAME, path: OTHER}}\n" + twoPlaced
	s := checked(t, strings.ReplaceAll(text, "NAME", "FINE"))
	wants(t, told(t, s, "secret-path-environment renamed /secrets/key/path"), "one", 1, []string{`write under "name" what "path" says`}, []string{"to keep"})
	oneEnd(t, "one", strings.ReplaceAll(text, "NAME", "FINE"), 0)
	s = checked(t, strings.ReplaceAll(text, "NAME", "''"))
	for _, id := range []string{"key", "two"} {
		wants(t, told(t, s, "secret-path-environment renamed /secrets/"+id+"/path"), "two", 1, []string{`write under "name" what "path" says`}, []string{"to keep", unreadHint})
	}
}
