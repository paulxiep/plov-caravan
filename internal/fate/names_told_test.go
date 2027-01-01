package fate

import (
	"slices"
	"strings"
	"testing"
)

// Where an entry gets one setting name from two things, a finding that speaks of such a name
// says so, and does not say that nothing has to change.

// twiceIn returns which sources give an entry one setting name, for each name that two give.
// Two details of one resource are two sources.
func twiceIn(f *file) map[gets][]source {
	out := map[gets][]source{}
	for entry, ids := range usedBy(f) {
		from := map[string][]source{}
		for _, id := range sortedKeys(ids) {
			for _, n := range afresh(f.tree, id) {
				if n.setting != "" && !slices.Contains(from[n.setting], n.source) {
					from[n.setting] = append(from[n.setting], n.source)
				}
			}
		}
		for setting, things := range from {
			if len(things) > 1 {
				out[gets{entry: entry, setting: setting}] = things
			}
		}
	}
	return out
}

// speaksOfAName says whether a finding is of a row that tells what name something is read
// under, or that an entry gets something, and is about one of the things or about what gives
// the entry one.
func speaksOfAName(f finding, entry string, things []source) bool {
	is := func(section, id string) bool {
		return slices.ContainsFunc(things, func(s source) bool { return s.section == section && s.id == id })
	}
	switch f.row.id {
	case "queue-not-used":
		return f.names[0] == entry && is("resources", textOf(mapOf(f.value)["from"]))
	case "entries-default-compose":
		return f.entry == entry
	case "secret-name-default":
		return is("secrets", f.names[0])
	case "shared-type-name", "shared-type-value":
		return is("resources", f.key)
	}
	return false
}

// saysTwice says whether a hint tells that all these sources give an entry one name: in one
// part of its sentence, which is about one name, or in the words that there are more.
func saysTwice(f *file, hint, entry string, things []source) bool {
	if strings.Contains(hint, "and more names come twice in the same way") {
		return true
	}
	for _, sentence := range strings.Split(hint, "; ") {
		for _, part := range strings.Split(sentence, ", and besides that ") {
			if strings.Contains(part, "one setting name") && (strings.Contains(part, quote(entry)) || strings.Contains(part, " and more entries would get")) &&
				!slices.ContainsFunc(things, func(from source) bool {
					several := slices.ContainsFunc(things, func(other source) bool { return other != from && other.whole() == from.whole() })
					return !strings.Contains(part, from.words(f, entry)) || from.section == "resources" && several && !strings.Contains(part, quote(from.detail))
				}) {
				return true
			}
		}
	}
	return false
}

// atRest counts the names that two things give an entry where a way ends.
type atRest struct {
	twice   int // all of them
	now     int // told of in the last report
	earlier int // told of in a report before, by a finding that another offer has since settled
	never   int // no finding on the way spoke of them: two keys that the format keeps gave them
}

func (a *atRest) add(b atRest) {
	a.twice, a.now, a.earlier, a.never = a.twice+b.twice, a.now+b.now, a.earlier+b.earlier, a.never+b.never
}

// untold returns the names that two things give an entry in a report of a way, of which a
// finding of that report speaks and none names both things. Those that are there at the end
// have to be told of where a finding on the way spoke of them, in the last report that did.
func untold(way []step) (wrong []string, end atRest) {
	told := map[gets]int{} // the last report that told of each, counted from 1
	for i, s := range way {
		all := twiceIn(s.f)
		for name, things := range all {
			spoke := false
			for k, f := range s.found {
				if speaksOfAName(f, name.entry, things) {
					spoke = true
				}
				if saysTwice(s.f, s.told[k].hint(), name.entry, things) {
					told[name] = i + 1
				}
			}
			if spoke && told[name] <= i {
				wrong = append(wrong, "an entry gets one name from two things, and no finding of the report says so")
			}
		}
		if i+1 < len(way) {
			continue
		}
		end.twice = len(all)
		for name, things := range all {
			// A finding can have spoken of a thing before a second one gave the name.
			before := slices.ContainsFunc(way, func(s step) bool {
				return slices.ContainsFunc(s.found, func(f finding) bool { return speaksOfAName(f, name.entry, things) })
			})
			switch {
			case told[name] == len(way):
				end.now++
			case told[name] > 0:
				end.earlier++
			case before:
				wrong = append(wrong, "at rest an entry gets one name from two things, and no finding on the way said so")
			default:
				end.never++
			}
		}
	}
	slices.Sort(wrong)
	return slices.Compact(wrong), end
}

func TestNoticeOfANameTwice(t *testing.T) {
	const dev = "targets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	const cloud = "targets: {prod: {runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l, key: k, region: r}, aws_profile: '', entries: {api: container, web: container}}}\n"
	const nothing = "nothing has to change"
	for _, c := range []struct {
		name, text, finding string
		says, never         []string
		offers              int
	}{
		{"the queue of a trigger and a secret", "name: s\nentries: {api: {uses: [queue-url], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {queue-url: {from: env}}\n" + dev,
			"queue-not-used default-changed /entries/api/triggers/0/queue", []string{`the resource "jobs"`, `the secret "queue-url"`}, []string{nothing}, 0},
		{"the queue of a trigger and a secret that says its name", "name: s\nentries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {key: {from: env, name: QUEUE_URL}}\n" + dev,
			"queue-not-used default-changed /entries/api/triggers/0/queue", []string{`the resource "jobs"`, `the secret "key"`}, []string{nothing}, 0},
		{"a secret in capital letters and a database", "name: s\nentries: {api: {uses: [db, database-url]}, web: {}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {database-url: {from: env}}\n" + cloud,
			"secret-name-default default-changed /secrets/database-url", []string{`the resource "db"`, `the secret "database-url"`, "lowercase"}, []string{"read the setting under the new name"}, 0},
		{"a resource named after its id and a secret", "name: s\nentries: {api: {uses: [b, b-url]}, web: {uses: [a]}}\nresources: {a: {type: db.sql, database: x}, b: {type: db.sql, database: x}}\nsecrets: {b-url: {from: env}}\n" + dev,
			"shared-type-name default-changed /resources/b", []string{`the resource "b"`, `the secret "b-url"`, `state under "settings"`}, nil, 1},
		{"the address of its own and a secret", "name: s\nentries: {api: {uses: [a, a-url]}, web: {uses: [b]}}\nresources: {a: {type: db.sql, database: x, composition: cloud-managed}, b: {type: db.sql, database: x, composition: cloud-managed}}\nsecrets: {a-url: {from: store, id: x}}\n" + cloud,
			"shared-type-value default-changed /resources/a", []string{`the resource "a"`, `the secret "a-url"`}, []string{nothing}, 0},
		{"what a wagon brings and a secret", "name: s\nentries: {api: {path: a, uses: [key]}, web: {path: b}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {key: {from: env, name: DATABASE_URL}}\nseams: {W: {impl: x, path: a, uses: [db]}}\ntargets: {dev: {runtime: docker-compose}}\n",
			"entries-default-compose default-changed /targets/dev", []string{`the resource "db"`, `the secret "key"`}, []string{nothing}, 0},
		{"what two wagons bring", "name: s\nentries: {api: {path: a}, web: {path: b}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {key: {from: env, name: DATABASE_URL}}\nseams: {W: {impl: x, path: a, uses: [db]}, X: {impl: x, path: ./a, uses: [key]}}\ntargets: {dev: {runtime: docker-compose}}\n",
			"entries-default-compose default-changed /targets/dev", []string{`the resource "db"`, `the secret "key"`}, []string{nothing}, 0},
		{"what an entry has beside a wagon", "name: s\nentries: {api: {path: a, uses: [db, key]}, web: {path: b}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {key: {from: env, name: DATABASE_URL}}\nseams: {W: {impl: x, path: a}}\ntargets: {dev: {runtime: docker-compose}}\n",
			"entries-default-compose default-changed /targets/dev", []string{`the resource "db"`, `the secret "key"`}, []string{nothing}, 0},
	} {
		if formerPlan(c.text) == nil {
			t.Errorf("%s: the old parser refuses the file", c.name)
		}
		s := checked(t, c.text)
		says := append([]string{`the entry "api"`, "one setting name", "from one source only", "one of them has to state another name"}, c.says...)
		wants(t, told(t, s, c.finding), c.name, c.offers, says, c.never)
		// With another name for the secret there is one source for each, and the words are the old ones.
		apart := strings.NewReplacer("name: QUEUE_URL", "name: OTHER", "name: DATABASE_URL", "name: OTHER", "queue-url", "q", "database-url", "token", "b-url", "tok", "a-url", "tok").Replace(c.text)
		wants(t, told(t, checked(t, apart), strings.ReplaceAll(c.finding, "database-url", "token")), c.name+", apart", c.offers, c.never, []string{"one setting name"})
	}
}

// TestNameThatStays: no offer gives an entry the name of a thing that would leave it by an
// offer, since no offer counts on another one.
func TestNameThatStays(t *testing.T) {
	s := checked(t, keepsItsName)
	wants(t, told(t, s, "secret-path-environment renamed /secrets/database-url/path"), "its new name is taken", 0, []string{"already gets that name from", `the secret "third"`}, nil)
	wants(t, told(t, s, "secret-path-environment renamed /secrets/other/path"), "so its name is not free", 0, []string{`the secret "database-url"`, "have to be changed together"}, nil)
	// Each of a row of them has its name from the next one, and the last from one that keeps it.
	long := checked(t, namesInTurn(4, 1))
	for _, id := range []string{"k1", "k2", "k3", "k4"} {
		says := "have to be changed together"
		if id == "k4" {
			says = "already gets that name from"
		}
		wants(t, told(t, long, "secret-path-environment renamed /secrets/"+id+"/path"), id, 0, []string{says}, nil)
	}
	free := checked(t, strings.ReplaceAll(keepsItsName, "name: API_KEY", "name: FREE"))
	wants(t, told(t, free, "secret-path-environment renamed /secrets/database-url/path"), "its name is free", 1, []string{`rename "path"`}, nil)
	wants(t, told(t, free, "secret-path-environment renamed /secrets/other/path"), "its name is not free yet", 0, []string{"have to be changed together"}, nil)
	way, _ := s.toTheEnd(t, 0)
	if twice := twiceIn(way[len(way)-1].f); len(twice) > 0 {
		t.Errorf("%v", twice)
	}
}

// TestQueueThatIsNamed: an author who names a queue, as the finding asks, is told at the next
// check that the entry has the name of its address already.
func TestQueueThatIsNamed(t *testing.T) {
	for _, secret := range []string{"queue-url: {from: env}", "queue-url: {from: env, name: QUEUE_URL}"} {
		text := "name: s\nentries: {api: {uses: [queue-url], triggers: [{queue: {from: c}}]}}\nresources: {c: {type: cache}, jobs: {type: queue}}\nsecrets: {" + secret + "}\n" + twoPlaced
		s := checked(t, strings.ReplaceAll(text, ", web: container", ""))
		wants(t, told(t, s, "queue-from changed /entries/api/triggers/0/queue/from"), secret, 2, []string{`name a resource with the type "queue"`}, nil)
		way, _ := s.toTheEnd(t, 0)
		if got := twiceIn(way[len(way)-1].f); len(got) != 1 {
			t.Errorf("%s: %v", secret, got)
		}
		if wrong, end := untold(way); len(wrong) > 0 || end.now != 1 {
			t.Errorf("%s: %q, %+v", secret, wrong, end)
		}
	}
}
