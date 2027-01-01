package fate

import (
	"strings"
	"testing"
)

// What an entry gets is judged on the file as it is: a name that something gives it now is
// taken, whatever is asked for the thing that gives it.

const (
	renamedPath = "secret-path-environment renamed /secrets/%/path"
	lostName    = "shared-type-name default-changed /resources/%"
	whichReads  = "decide which of them the code reads under that name"
	byHandAlone = "have to be changed together"
	taken       = "already gets that name from"
)

func findingOf(finding, id string) string { return strings.ReplaceAll(finding, "%", id) }

func TestNamesThatChangeTogether(t *testing.T) {
	const web = "web: {uses: [b, d]}"
	const secrets = "b: {from: env, path: D}, d: {from: env, path: B}"
	var hints []string
	for name, text := range map[string]string{
		"alone":                       "name: s\nentries: {api: {}, " + web + "}\nsecrets: {" + secrets + "}\n" + twoPlaced,
		"beside a row of another one": "name: s\nentries: {api: {uses: [a, c, last]}, " + web + "}\nsecrets: {a: {from: env, path: T}, last: {from: env, name: T}, c: {from: vault, path: A}, " + secrets + "}\n" + twoPlaced,
		"with that row settled":       "name: s\nentries: {api: {uses: [a, c, last]}, " + web + "}\nsecrets: {a: {from: env, name: T}, last: {from: env, name: Z}, c: {from: env, path: A}, " + secrets + "}\n" + twoPlaced,
	} {
		s := checked(t, text)
		for _, id := range []string{"b", "d"} {
			c := told(t, s, findingOf(renamedPath, id))
			wants(t, c, name, 0, []string{byHandAlone, `the entry "web"`, `the secret "b"`, `the secret "d"`}, []string{whichReads, "one setting name", "check the definition again", "rename"})
			if id == "b" {
				hints = append(hints, c.hint())
			}
		}
		oneEnd(t, name, text, 0)
	}
	for _, hint := range hints {
		if hint != hints[0] {
			t.Errorf("one swap is told in two ways:\n%s\n%s", hints[0], hint)
		}
	}
}

// A name is asked for also by an offer that is withheld for something else.
func TestNameThatAnOfferInWaitTakes(t *testing.T) {
	// "two" keeps its name now, and its own finding cannot be followed: another gives what it asks for.
	const text = "name: s\nentries: {api: {uses: [one, two, last]}, web: {}}\nsecrets: {one: {from: env, path: TWO}, two: {from: env, path: T}, last: {from: env, name: T}}\n" + twoPlaced
	s := checked(t, text)
	wants(t, told(t, s, findingOf(renamedPath, "one")), "the first of a row", 0, []string{byHandAlone, `the secret "two"`}, []string{whichReads})
	wants(t, told(t, s, findingOf(renamedPath, "two")), "the last of a row", 0, []string{taken + ` the secret "last"`}, []string{byHandAlone})
	// The offer for "two" is withheld as well for what its other entry gets, and still asks for the name.
	free := checked(t, "name: s\nentries: {api: {uses: [one, two]}, web: {uses: [two, last]}}\nsecrets: {one: {from: env, path: T}, two: {from: env, path: T}, last: {from: env, name: T}}\n"+twoPlaced)
	wants(t, told(t, free, findingOf(renamedPath, "one")), "a free name", 0, []string{whichReads}, nil)
}

func TestOldNameThatSomethingElseHas(t *testing.T) {
	const rest = "secrets: {key: {from: env, name: REDIS_URL}}\n" + twoPlaced
	for name, resources := range map[string]string{
		"both in one entry": "{c: {type: cache}, d: {type: cache}}",
		"another name":      "{c: {type: cache, settings: {url: MINE}}, d: {type: cache, settings: {url: YOURS}}}",
	} {
		s := checked(t, "name: s\nentries: {api: {uses: [c, d, key]}, web: {}}\nresources: "+resources+"\n"+rest)
		for _, id := range []string{"c", "d"} {
			wants(t, told(t, s, findingOf(lostName, id)), name, 0, []string{taken + ` the secret "key"`, `the entry "api"`, "decide which"}, []string{`state the name in its "settings"`, "decide which names"})
		}
	}
	// Without the secret the author is asked which of the two has the old name.
	s := checked(t, "name: s\nentries: {api: {uses: [c, d]}, web: {}}\nresources: {c: {type: cache}, d: {type: cache}}\n"+twoPlaced)
	wants(t, told(t, s, findingOf(lostName, "c")), "no other source", 0, []string{whichOfTheType}, []string{taken})
	// Where "settings" is no map, that is still said.
	s = checked(t, "name: s\nentries: {api: {uses: [c, key]}, web: {}}\nresources: {c: {type: cache, settings: 5}, d: {type: cache}}\n"+rest)
	wants(t, told(t, s, findingOf(lostName, "c")), "settings that are no map", 0, []string{taken + ` the secret "key"`, `"settings" has to hold`}, []string{"decide which names"})
}

func TestNoticeStaysWithoutTheOffer(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [a, a-url, key]}, web: {uses: [b]}}\nresources: {a: {type: cache}, b: {type: cache}MORE}\nsecrets: {a-url: {from: env}, key: {from: env, name: NAME}}\nWAGONS" + twoPlaced
	const notice = `one setting name from the resource "a" and from the secret "a-url"`
	for _, c := range []struct {
		name, setting, more, wagons string
		offers                      int
		says                        string
	}{
		{"nothing withholds it", "FREE", "", "", 1, "to use these names"},
		{"a secret has the old name", "REDIS_URL", "", "", 0, taken + ` the secret "key"`},
		{"a wagon is open", "FREE", ", c: {type: cache}", "seams: {W: {impl: x, uses: [c]}}\n", 0, "depends on"},
	} {
		s := checked(t, strings.NewReplacer("MORE", c.more, "NAME", c.setting, "WAGONS", c.wagons).Replace(text))
		wants(t, told(t, s, findingOf(lostName, "a")), c.name, c.offers, []string{notice, "as it is", c.says}, nil)
	}
	unread := checked(t, strings.NewReplacer("a-url, key", "a-url, key, f", "MORE", ", f: {type: search, settings: {url: }}", "NAME", "FREE", "WAGONS", "").Replace(text))
	wants(t, told(t, unread, findingOf(lostName, "a")), "beside a thing that is unread", 0, []string{notice, unreadHint}, nil)
}

// To name a queue in "uses" is judged by what gives its name now, and the path of a wagon has
// nothing to do with a name.
func TestOfferBesideANameThatComesTwice(t *testing.T) {
	const queue = "name: s\nentries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {key: {from: env, name: NAME}}\nseams: {W: {impl: x, uses: [jobs]}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	const wagon = "wagon-uses dropped /seams/W/uses"
	notice := []string{"one setting name", `the resource "jobs"`, `the secret "key"`}
	s := checked(t, strings.ReplaceAll(queue, "NAME", "QUEUE_URL"))
	wants(t, told(t, s, wagon), "a queue that is bound", 0, []string{taken + ` the secret "key"`, `the resource "jobs"`}, []string{`to "uses"`})
	wants(t, told(t, s, "queue-not-used default-changed /entries/api/triggers/0/queue"), "its finding", 0, notice, nil)
	wants(t, told(t, checked(t, strings.ReplaceAll(queue, "NAME", "OTHER")), wagon), "a queue with a name of its own", 1, []string{`to "uses"`}, []string{"one setting name"})

	const path = "name: s\nentries: {api: {path: a, uses: [db, key]}, web: {path: b}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {key: {from: env, name: NAME}}\nseams: {W: {path: a}}\ntargets: {dev: {runtime: docker-compose}}\n"
	s = checked(t, strings.ReplaceAll(path, "NAME", "DATABASE_URL"))
	wants(t, told(t, s, "wagon-path dropped /seams/W/path"), "the path of a wagon", 1, nil, []string{"one setting name"})
	wants(t, told(t, checked(t, strings.ReplaceAll(path, "NAME", "OTHER")), "wagon-path dropped /seams/W/path"), "the path, with nothing doubled", 1, nil, nil)

	for _, text := range []string{strings.ReplaceAll(queue, "NAME", "QUEUE_URL"), strings.ReplaceAll(path, "NAME", "DATABASE_URL")} {
		way, _ := checked(t, text).toTheEnd(t, 0)
		if wrong, end := untold(way); len(wrong) > 0 || end.never > 0 {
			t.Errorf("%s\n%q, %+v", text, wrong, end)
		}
		oneEnd(t, "a name twice", text, 0)
	}
}

func TestNameThatAnotherSecretHasByDefault(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key, mine]}}\nsecrets: {key: {from: env, name: '', path: MINE}, mine: {from: env, path: FREE}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	s := checked(t, text)
	wants(t, told(t, s, findingOf(renamedPath, "key")), "the name of the other", 0, []string{byHandAlone, `the secret "mine"`}, []string{"write under", "to keep"})
	wants(t, told(t, s, findingOf(renamedPath, "mine")), "the one that has it", 0, []string{`the secret "key" ` + unreadHint}, []string{"rename"})
}

func TestListingAnEntryOnAnyTarget(t *testing.T) {
	const cloud = "{runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l, key: k, region: r}, aws_profile: '', entries: {api: lambda}, seams: {W: container}}"
	for name, target := range map[string]string{"on a cloud": cloud, "on compose": "{runtime: docker-compose, entries: {api: lambda}}"} {
		for _, c := range []struct {
			things string
			offers int
			says   []string
		}{
			{"resources: {f: {type: cache, settings: 5}, g: {type: search}}", 0, []string{`the resource "f" ` + unreadHint}},
			{"resources: {f: {type: cache, settings: {url: SAME}}, g: {type: search, settings: {url: SAME}}}", 0, []string{"one setting name", `the entry "api"`, `the resource "f"`, `the resource "g"`}},
			{"resources: {f: {type: cache}, g: {type: search}}", 1, nil},
		} {
			s := checked(t, "name: s\nentries: {api: {uses: [f, g]}}\n"+c.things+"\nseams: {W: {impl: x, provider: api}}\ntargets: {prod: "+target+"}\n")
			found := false
			for i, f := range s.found {
				if strings.HasPrefix(f.exact(), "/targets/prod/entries") {
					found = true
					wants(t, s.told[i], name+", "+c.things, c.offers, c.says, nil)
				}
			}
			if !found {
				t.Errorf("%s: %q", name, labels(s.found))
			}
		}
	}
}

func TestEmptyNameBesideAPath(t *testing.T) {
	const both = "secrets: {key: {from: env, name: '', path: MINE}, two: {from: env, name: '', path: OTHER}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	for _, secrets := range []string{both, strings.Replace(both, "name: ''", "name: FINE", 1), strings.ReplaceAll(both, "name: ''", "name: 7")} {
		text := "name: s\nentries: {api: {uses: [key, two]}}\n" + secrets
		s := checked(t, text)
		versioned := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, nil)
		for _, id := range []string{"key", "two"} {
			c := told(t, s, findingOf(renamedPath, id))
			if strings.Contains(secrets, "FINE") && id == "key" {
				wants(t, c, "a name beside one that cannot be read", 1, []string{`the secret "two" ` + unreadHint, `to keep "name"`}, []string{"write under"})
				continue
			}
			hint, _ := versioned.Hint("/secrets/"+id+"/path", true)
			for _, hint := range []string{c.hint(), hint} {
				if !strings.Contains(hint, `write under "name" what "path" says`) || strings.Contains(hint, "to keep") {
					t.Errorf("%s: %s", id, hint)
				}
			}
		}
	}
}

func TestWhatCannotBeReadIsNamed(t *testing.T) {
	const file = "name: s\nentries: {api: {uses: [f, key]}, web: {uses: [other]}}\nresources: {f: {type: TYPE}}\nsecrets: {key: {from: env, path: MINE}, other: {from: env, path: OURS}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container, web: container}, composition: {f: WORD}}}\n"
	for _, c := range []struct {
		kind, word, says, versioned string
		never                       []string
	}{
		{"bucket", "local", `the target "dev"`, "a target", []string{"resource", unreadHint}},
		{"blob", "oss-local", `the "type" of the resource "f"`, `the "type" of a resource`, []string{unreadHint, "target"}},
		{"cache, settings: 5", "oss-local", `the resource "f" ` + unreadHint, "a resource " + unreadHint, []string{"target"}},
	} {
		text := strings.NewReplacer("TYPE", c.kind, "WORD", c.word).Replace(file)
		s := checked(t, text)
		wants(t, told(t, s, findingOf(renamedPath, "key")), c.kind, 0, []string{c.says, "correct it first"}, c.never)
		wants(t, told(t, s, findingOf(renamedPath, "other")), c.kind+", another entry", 1, nil, nil)
		hint, _ := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, nil).Hint("/secrets/key/path", true)
		if !strings.Contains(hint, c.versioned) || strings.Contains(hint, `"dev"`) || strings.Contains(hint, `"f"`) {
			t.Errorf("%s, with a version: %s", c.kind, hint)
		}
	}
}
