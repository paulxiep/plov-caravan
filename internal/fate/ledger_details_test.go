package fate

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/naming"
)

// Two details of one resource are two sources of a name, and what is said of names is said of
// one name at a time.

const (
	ownNames     = "each needs a name of its own"
	oneOfThem    = "one source only: one of them has to state another name"
	eachOfThese  = "one source only: for each of these names, one of them has to state another name"
	moreOfThem   = ", and more names come twice in the same way"
	settingsCome = "a queue named here gives the entry its settings: compare them with what the entry gets already, and check the definition again before the version is stated"
)

// oneName is the part of a sentence about one name.
func oneName(entries string, sources ...string) string {
	last := len(sources) - 1
	said := "from " + sources[last]
	if last > 0 {
		said = "from " + strings.Join(sources[:last], ", from ") + " and " + said
	}
	return entries + " would get one setting name " + said
}

func TestNameThatAnotherDetailHas(t *testing.T) {
	const both = `the details "host" and "url" of the resource "db"`
	const text = "name: s\nentries: {api: {uses: [USES]}}\nresources: {db: {type: db.sql, database: app, settings: {SETTINGS}}, other: {type: db.sql, database: test}}\nsecrets: {key: {from: env, name: NAME}}\n" + apiPlaced
	const offer = `state under "settings" of the resource "url" as "DATABASE_URL"`
	for _, c := range []struct {
		name, uses, settings, secret string
		decision                     decision
	}{
		{"the host has it", "db", "host: DATABASE_URL", "EXTRA", decision{typeNameOf("db"), 0, []string{oneName(`the entry "api"`, both), ownNames}, []string{offer}}},
		{"the host has another name", "db", "host: CUSTOM_HOST", "EXTRA", decision{typeNameOf("db"), 1, []string{offer}, []string{ownNames, nameTwice}}},
		{"the host has it, beside a secret", "db, key", "host: DATABASE_URL", "EXTRA", decision{typeNameOf("db"), 0, []string{oneName(`the entry "api"`, both), ownNames}, []string{offer}}},
		{"a secret has it as well", "db, key", "host: DATABASE_URL", "DATABASE_URL", decision{typeNameOf("db"), 0, []string{hasAnOwner + ` the secret "key"`, both, ownNames}, []string{offer}}},
		{"the address states another name", "db", "host: DATABASE_URL, url: MINE", "EXTRA", decision{typeNameOf("db"), 0, []string{"with its old name back", both, ownNames}, []string{offer, "decide which names"}}},
	} {
		file := strings.NewReplacer("USES", c.uses, "SETTINGS", c.settings, "NAME", c.secret).Replace(text)
		s := ruledSo(t, c.name, file, c.decision)
		for i, f := range s.found {
			for k := range s.told[i].offers {
				settings := mapOf(s.next(t, s.edits(t, i, k)).f.resource("db")["settings"])
				if settings["host"] == settings["url"] {
					t.Errorf("%s: after %s the settings are %v", c.name, label(f), settings)
				}
			}
		}
	}
}

// The setting that says which engine a queue has is a source like any other, also where the
// entry gets nothing but the queue, and to list such an entry on a target waits as well.
func TestOneThingThatGivesANameTwice(t *testing.T) {
	for _, c := range []struct{ name, kind, settings, says string }{
		{"two details", "db.sql, database: x", "{host: SAME, url: SAME}", oneName(`the entry "api"`, `the details "host" and "url" of the resource "db"`)},
		{"a detail and the engine", "queue", "{url: CARAVAN_QUEUE_BACKEND}", oneName(`the entry "api"`, `Caravan, which says there what engine "queue" has`, `the resource "db"`)},
	} {
		text := "name: s\nentries: {api: {uses: [db]}}\nresources: {db: {type: " + c.kind + ", settings: " + c.settings + "}}\n"
		ruledSo(t, c.name, text+apiDeployed, decision{runtimeFinding("prod"), 0, []string{c.says + ", and an entry can have a name from " + oneOfThem}, []string{`write "aws"`}})
		ruledSo(t, c.name, text+strings.Replace(apiPlaced, "container", "lambda", 1), decision{"entry-lambda not-carried /targets/dev/entries/api", 0, []string{c.says}, nil})
		// A wagon does not bring it to an entry either.
		wagon := strings.Replace(text, "uses: [db]", "", 1) + "seams: {W: {impl: x, provider: api, uses: [db]}}\n" + apiPlaced
		ruledSo(t, c.name, wagon, decision{"wagon-uses dropped /seams/W/uses", 0, []string{nameTwice}, []string{`to "uses"`}})
	}
}

// The names that a resource has where it states none are all different, for any id, so that
// such a resource is not looked at for a name that comes twice.
func TestNamesThatNothingStatesDiffer(t *testing.T) {
	for _, kind := range []string{"db.sql", "queue", "bucket", "cache", "kv", "search", "volume"} {
		selector := naming.Selector(kind)
		for _, sole := range []bool{true, false} {
			seen := map[string]bool{selector: selector != ""}
			for _, n := range (naming.Resource{ID: "x", Type: kind, Sole: sole}).Names() {
				if seen[n.Setting] || !sole && strings.HasSuffix(selector, strings.TrimPrefix(n.Setting, "X")) {
					t.Errorf("%s, sole %v: %s comes twice, or can", kind, sole, n.Setting)
				}
				seen[n.Setting] = true
			}
		}
	}
}

func TestNamesAreToldOneByOne(t *testing.T) {
	const four = "one: {from: env, name: LEFT}, two: {from: env, name: LEFT}, three: {from: env, name: RIGHT}, four: {from: env, name: RIGHT}"
	const pairs = "a: {from: env, name: A}, b: {from: env, name: A}, c: {from: env, name: B}, d: {from: env, name: B}, e: {from: env, name: C}, f: {from: env, name: C}"
	const api, web = `the entry "api"`, `the entry "web"`
	secrets := func(ids ...string) (out []string) {
		for _, id := range ids {
			out = append(out, `the secret "`+id+`"`)
		}
		return out
	}
	const besides = ", and besides that "
	const hidden = "an entry would get one setting name from a secret and from a secret"
	for _, c := range []struct {
		name, entries, secrets, with, without, end string
	}{
		{"two names of one entry", "api: {uses: [one, two, three, four]}", four,
			oneName(api, secrets("one", "two")...) + besides + oneName(api, secrets("four", "three")...), hidden + besides + hidden, eachOfThese},
		{"a name of each entry", "api: {uses: [one, two]}, web: {uses: [three, four]}", four,
			oneName(api, secrets("one", "two")...) + besides + oneName(web, secrets("four", "three")...), hidden + besides + hidden, eachOfThese},
		{"four sources of one name", "api: {uses: [one, two, three, four]}", strings.ReplaceAll(four, "RIGHT", "LEFT"),
			oneName(api, secrets("four", "one", "three", "two")...), "an entry would get one setting name from a secret, from a secret, from a secret and from a secret", oneOfThem},
		{"one pair of two entries", "api: {uses: [one, two]}, web: {uses: [one, two]}", four,
			oneName(`the entries "api" and "web"`, secrets("one", "two")...), "some entries would get one setting name from a secret and from a secret", oneOfThem},
		{"three names", "api: {uses: [a, b, c, d, e, f]}", pairs,
			oneName(api, secrets("a", "b")...) + besides + oneName(api, secrets("c", "d")...) + besides + oneName(api, secrets("e", "f")...), hidden + besides + hidden + besides + hidden, eachOfThese},
		{"four names", "api: {uses: [a, b, c, d, e, f, g, h]}", pairs + ", g: {from: env, name: D}, h: {from: env, name: D}",
			oneName(api, secrets("a", "b")...) + besides + oneName(api, secrets("c", "d")...) + besides + oneName(api, secrets("e", "f")...) + moreOfThem, hidden + besides + hidden + besides + hidden + moreOfThem, eachOfThese},
		{"four names of two entries", "api: {uses: [a, b, c, d]}, web: {uses: [e, f, g, h]}", pairs + ", g: {from: env, name: D}, h: {from: env, name: D}",
			oneName(api, secrets("a", "b")...) + besides + oneName(api, secrets("c", "d")...) + besides + oneName(web, secrets("e", "f")...) + moreOfThem, hidden + besides + hidden + besides + hidden + moreOfThem, eachOfThese},
	} {
		placed := "api: container"
		if strings.Contains(c.entries, "web") {
			placed += ", web: container"
		}
		text := "name: s\nentries: {" + c.entries + "}\nsecrets: {" + c.secrets + "}\ntargets: {prod: {" + onFargate + ", entries: {" + placed + "}}}\n"
		never := []string{`write "aws"`, "LEFT", "RIGHT"}
		const rule = ", and an entry can have a name from "
		ruledSo(t, c.name, text, decision{runtimeFinding("prod"), 0, []string{c.with + rule + c.end}, never})
		wants(t, saying(hintOf(t, text, "/targets/prod/runtime")), c.name+", with a version", 0, []string{c.without + rule + c.end}, never)
	}
}

// What withholds an offer is told in the same way, for each name and for the entries that
// have the name from the same source.
func TestOwnersAreToldOneByOne(t *testing.T) {
	const owned = "would get one setting name from the resource \"d\", and it already gets that name from "
	entries := ruledSo(t, "an owner in each entry", "name: s\nentries: {api: {uses: [d, one]}, web: {uses: [d, two]}}\nresources: {d: {type: cache}, e: {type: cache}}\nsecrets: {one: {from: env, name: REDIS_URL}, two: {from: env, name: REDIS_URL}}\n"+twoPlaced,
		decision{typeNameOf("d"), 0, []string{`the entry "api" ` + owned + `the secret "one", and besides that the entry "web" ` + owned + `the secret "two"`, "for each of these names, decide which of these bindings changes"}, []string{`the entries "api" and "web" would`}})
	followedSafely(t, "an owner in each entry", textOfTree(t, entries.tree))
	ruledSo(t, "an owner of each name", "name: s\nentries: {api: {uses: [d, one, two]}}\nresources: {d: {type: bucket}, e: {type: bucket}}\nsecrets: {one: {from: env, name: S3_BUCKET}, two: {from: env, name: AWS_REGION}}\n"+apiPlaced,
		decision{typeNameOf("d"), 0, []string{`the entry "api" ` + owned + `the secret "two", and besides that the entry "api" ` + owned + `the secret "one"`}, []string{`the secret "one" or`}})
}

func TestQuestionOfAQueueThatCanMeetSomething(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [USES], triggers: [ASKS]}}\nresources: {bad: {type: kv}, worse: {type: cache}, QUEUES}\nsecrets: {key: {from: env, name: NAME}}\n" + apiPlaced
	const once, twice = "{queue: {from: bad}}", "{queue: {from: bad}}, {queue: {from: worse}}"
	const same = "jobs: {type: queue, settings: {url: SAME}}, more: {type: queue, settings: {url: SAME}}"
	for _, c := range []struct {
		name, uses, asks, queues, secret string
		meets                            bool
	}{
		{"the only queue has the name of a secret", "key", once, "jobs: {type: queue}", "QUEUE_URL", true},
		{"the secret has the name that says which engine", "key", once, "jobs: {type: queue}", "CARAVAN_QUEUE_BACKEND", true},
		{"nothing has it", "key", once, "jobs: {type: queue}", "OTHER", false},
		{"the entry does not use the secret", "", once, "jobs: {type: queue}", "QUEUE_URL", false},
		{"the entry uses the queue already", "jobs", once, "jobs: {type: queue}", "OTHER", false},
		{"it uses the queue, and the secret has the name", "jobs, key", once, "jobs: {type: queue}", "QUEUE_URL", false},
		{"two questions, and two queues with one name", "", twice, same, "OTHER", true},
		{"one question, and two queues with one name", "", once, same, "OTHER", false},
		{"two questions, and the entry uses both", "jobs, more", twice, same, "OTHER", false},
		{"one question, and the entry uses one of the two", "jobs", once, same, "OTHER", true},
		{"two questions, and names of their own", "", twice, "jobs: {type: queue}, more: {type: queue}", "OTHER", false},
		{"a queue that gives one name twice itself", "", once, "jobs: {type: queue, settings: {url: CARAVAN_QUEUE_BACKEND}}", "OTHER", true},
	} {
		s := checked(t, strings.NewReplacer("USES", c.uses, "ASKS", c.asks, "QUEUES", c.queues, "NAME", c.secret).Replace(text))
		for i, f := range s.found {
			if f.row.id != "queue-from" {
				continue
			}
			says, never := []string{`name a resource with the type "queue", or remove the trigger`}, []string{settingsCome}
			if c.meets {
				says, never = []string{says[0] + "; " + settingsCome}, nil
			}
			wants(t, s.told[i], c.name, 2, says, never)
		}
	}
}
