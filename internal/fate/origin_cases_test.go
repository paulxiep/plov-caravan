package fate

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// Fixed files in which a name comes from two origins, or would. What is expected follows from
// the table of names and from the rule, and is compared with the count in originsOf.

// holdsDetails says that a hint names two details of a resource as what would have one name.
func holdsDetails(t *testing.T, name, hint, details string) {
	t.Helper()
	for _, words := range []string{"the details " + details + ` of the resource "db"`, "each needs a name of its own"} {
		if !strings.Contains(hint, words) {
			t.Errorf("%s: the hint does not say %q: %s", name, words, hint)
		}
	}
}

// followsApart follows each offer of a finding, and says that no name comes from more origins.
func followsApart(t *testing.T, name string, s step, want string) {
	t.Helper()
	at := slices.IndexFunc(s.found, func(f finding) bool { return label(f) == want })
	if at < 0 {
		t.Fatalf("%s: no finding %q among %q", name, want, labels(s.found))
	}
	for k := range s.told[at].offers {
		after := s.next(t, s.edits(t, at, k))
		if worse := worsened(originsOf(t, s.tree), originsOf(t, after.tree)); len(worse) > 0 {
			t.Errorf("%s: after offer %d %q", name, k, worse)
		}
	}
}

// A name that a detail of a resource has is not offered to another detail of it.
func TestOriginDetailsOfOneResource(t *testing.T) {
	const deployed = "targets: {prod: {" + onFargate + ", default_composition: cloud-managed, entries: {api: container}}}\n"
	for _, c := range []struct {
		name, uses, kind, settings, targets string
		offers                              int
		details                             string // those of which the hint speaks, where nothing is offered
		says                                string // else
	}{
		{"the host has the name of the address", "db", "db.sql", "{host: DATABASE_URL}", apiPlaced, 0, `"host" and "url"`, ""},
		{"the same beside a secret", "db, key", "db.sql", "{host: DATABASE_URL}", apiPlaced, 0, `"host" and "url"`, ""},
		{"the same on a managed target", "db", "db.sql", "{host: DATABASE_URL}", deployed, 0, `"host" and "url"`, ""},
		{"the password has it", "db", "db.sql", "{password: DATABASE_URL}", apiPlaced, 0, `"password" and "url"`, ""},
		{"a name of its own", "db", "db.sql", "{host: CUSTOM_HOST}", apiPlaced, 1, "", `"url" as "DATABASE_URL"`},
		{"a name of its own beside a secret", "db, key", "db.sql", "{host: CUSTOM_HOST}", apiPlaced, 1, "", `"url" as "DATABASE_URL"`},
		{"the address has another name, so that words ask for the old one", "db", "db.sql", "{host: DATABASE_URL, url: OTHER}", apiPlaced, 0, `"host" and "url"`, ""},
		{"a bucket whose region has the name of the bucket", "db", "bucket", "{region: S3_BUCKET}", deployed, 0, `"bucket" and "region"`, ""},
		{"the same beside a secret, with a local engine", "db, key", "bucket", "{region: S3_BUCKET}", apiPlaced, 0, `"bucket" and "region"`, ""},
		{"a bucket whose region has its own name", "db", "bucket", "{region: AWS_REGION}", deployed, 1, "", `"bucket" as "S3_BUCKET"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := fmt.Sprintf("name: s\nentries: {api: {uses: [%s]}}\nresources: {db: {type: %s, settings: %s}, other: {type: %s}}\nsecrets: {key: {from: env, name: EXTRA}}\n%s", c.uses, c.kind, c.settings, c.kind, c.targets)
			if formerPlan(text) == nil {
				t.Fatal("the old parser refuses the file")
			}
			s := checked(t, text)
			got := told(t, s, typeNameOf("db"))
			if len(got.offers) != c.offers {
				t.Errorf("%d offers, want %d: %s", len(got.offers), c.offers, got.hint())
			}
			if c.details != "" {
				holdsDetails(t, c.name, got.hint(), c.details)
			} else if !strings.Contains(got.hint(), c.says) || strings.Contains(got.hint(), "each needs a name of its own") {
				t.Errorf("the hint is %s", got.hint())
			}
			followsApart(t, c.name, s, typeNameOf("db"))
		})
	}
}

// An entry that gets nothing but one resource can have a name twice, by two details.
func TestOriginTwoDetailsAreAFact(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [db]}}\nresources: {db: {type: db.sql, settings: {host: SAME, url: SAME}}}\n" + apiDeployed
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses the file")
	}
	says := []string{nameTwice, `"host"`, `"url"`}
	wants(t, told(t, checked(t, text), runtimeFinding("prod")), "in the finding", 0, append(says, `the entry "api"`, `the resource "db"`), []string{`write "aws"`})
	hint := hintOf(t, text, "/targets/prod/runtime")
	for _, words := range says {
		if !strings.Contains(hint, words) {
			t.Errorf("with a version the hint does not say %q: %s", words, hint)
		}
	}
	if strings.Contains(hint, `write "aws"`) || strings.Contains(hint, `"db"`) || strings.Contains(hint, "SAME") {
		t.Errorf("with a version the hint is %s", hint)
	}
	apart := strings.Replace(text, "host: SAME", "host: OWN", 1)
	wants(t, told(t, checked(t, apart), runtimeFinding("prod")), "apart", 1, []string{`write "aws"`}, []string{nameTwice})
}

// pairsOf makes a file in which each pair of letters is two secrets with one name.
func pairsOf(uses map[string]string, names string) string {
	var entries, placed, secrets []string
	for _, entry := range sortedKeys(uses) {
		entries = append(entries, entry+": {uses: ["+uses[entry]+"]}")
		placed = append(placed, entry+": container")
	}
	for _, one := range strings.Fields(names) {
		id, name, _ := strings.Cut(one, "=")
		secrets = append(secrets, id+": {from: env, name: "+name+"}")
	}
	return "name: s\nentries: {" + strings.Join(entries, ", ") + "}\nsecrets: {" + strings.Join(secrets, ", ") + "}\n" +
		"targets: {prod: {" + onFargate + ", entries: {" + strings.Join(placed, ", ") + "}}}\n"
}

// Each part of the sentence of a runtime is about one name of an entry, in both ways in which
// a hint is shown.
func TestOriginGroupsAreApart(t *testing.T) {
	const four = "one=LEFT two=LEFT three=RIGHT four=RIGHT"
	const ten = "a=A_ONE b=A_ONE c=B_ONE d=B_ONE e=C_ONE f=C_ONE g=D_ONE h=D_ONE i=E_ONE j=E_ONE"
	secrets := func(ids ...string) string {
		slices.Sort(ids)
		return "secrets " + strings.Join(ids, ", secrets ")
	}
	for _, c := range []struct {
		name  string
		uses  map[string]string
		names string
		want  []string // entries and things of each part, or nil where only the number is known
		parts int
		each  int // how many secrets a part names
		more  bool
	}{
		{"two pairs of one entry", map[string]string{"api": "one, two, three, four"}, four, []string{"api: " + secrets("one", "two"), "api: " + secrets("three", "four")}, 2, 2, false},
		{"a pair of each entry", map[string]string{"api": "one, two", "web": "three, four"}, four, []string{"api: " + secrets("one", "two"), "web: " + secrets("three", "four")}, 2, 2, false},
		{"four with one name", map[string]string{"api": "one, two, three, four"}, strings.ReplaceAll(four, "RIGHT", "LEFT"), []string{"api: " + secrets("one", "two", "three", "four")}, 1, 4, false},
		{"three pairs", map[string]string{"api": "a, b, c, d, e, f"}, ten, []string{"api: " + secrets("a", "b"), "api: " + secrets("c", "d"), "api: " + secrets("e", "f")}, 3, 2, false},
		{"five pairs", map[string]string{"api": "a, b, c, d, e, f, g, h, i, j"}, ten, nil, 3, 2, true},
		{"five pairs of two entries", map[string]string{"api": "a, b, c, d, e, f", "web": "g, h, i, j"}, ten, nil, 3, 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := pairsOf(c.uses, c.names)
			if formerPlan(text) == nil {
				t.Fatal("the old parser refuses the file")
			}
			s := checked(t, text)
			said := told(t, s, runtimeFinding("prod"))
			if len(said.offers) > 0 {
				t.Errorf("a runtime is offered: %s", said.hint())
			}
			for shown, hint := range map[string]string{"with the ids": said.hint(), "without them": hintOf(t, text, "/targets/prod/runtime")} {
				parts := groupsIn(hint)
				if len(parts) != c.parts {
					t.Errorf("%s: %d parts, want %d: %s", shown, len(parts), c.parts, hint)
				}
				if strings.Contains(hint, moreNames) != c.more {
					t.Errorf("%s: more names are told of: %v: %s", shown, !c.more, hint)
				}
				if strings.Contains(hint, forEachName) != (c.parts > 1) {
					t.Errorf("%s: the end does not fit %d parts: %s", shown, c.parts, hint)
				}
				if c.parts == 1 && !strings.Contains(hint, "one source only: one of them has to state another name") {
					t.Errorf("%s: one group does not read as before: %s", shown, hint)
				}
				if last := strings.LastIndex(hint, getsOne); c.more && strings.Index(hint, moreNames) < last {
					t.Errorf("%s: the words about more names do not follow the parts: %s", shown, hint)
				}
				if strings.Contains(hint, "LEFT") || strings.Contains(hint, "RIGHT") || strings.Contains(hint, "_ONE") {
					t.Errorf("%s: a setting name is printed: %s", shown, hint)
				}
				var got []string
				for _, p := range parts {
					got = append(got, strings.Join(p.entries, ", ")+": "+strings.Join(p.things, ", "))
					if shown == "without them" {
						if n := strings.Count(p.words, "from a secret"); n != c.each || len(p.things)+len(p.entries) > 0 || !strings.Contains(p.words, "an entry"+getsOne) {
							t.Errorf("%s: a part has %d secrets, want %d of one entry: %s", shown, n, c.each, p.words)
						}
					} else if len(p.things) != c.each || len(p.entries) != 1 {
						t.Errorf("%s: a part names %v and %v", shown, p.entries, p.things)
					}
				}
				slices.Sort(got)
				if shown == "with the ids" {
					slices.Sort(c.want)
					if c.want != nil && !slices.Equal(got, c.want) {
						t.Errorf("the parts are %q, want %q", got, c.want)
					}
					if wrong := mixed(parts, originsOf(t, s.tree)); len(wrong) > 0 {
						t.Errorf("%q: %s", wrong, hint)
					}
				}
			}
		})
	}
}

// Entries are named together only where they get the name from the very same things.
func TestOriginGroupsOfSeveralEntries(t *testing.T) {
	for _, c := range []struct {
		name  string
		uses  map[string]string
		names string
		most  int
	}{
		{"the same pair", map[string]string{"api": "one, two", "web": "one, two"}, "one=SAME two=SAME", 2},
		{"one of them gets a third", map[string]string{"api": "one, two", "web": "one, two, three"}, "one=SAME two=SAME three=SAME", 2},
	} {
		text := pairsOf(c.uses, c.names)
		if formerPlan(text) == nil {
			t.Errorf("%s: the old parser refuses the file", c.name)
		}
		s := checked(t, text)
		hint := told(t, s, runtimeFinding("prod")).hint()
		parts := groupsIn(hint)
		all := originsOf(t, s.tree)
		if wrong := append(mixed(parts, all), missing(parts, all, sortedKeys(c.uses))...); len(wrong) > 0 || len(parts) > c.most {
			t.Errorf("%s: %q: %s", c.name, wrong, hint)
		}
	}
}

// The question which queue a trigger means says that the answer can bring a conflict, where
// one can.
func TestOriginOfAQueueThatIsNamed(t *testing.T) {
	const ask, twice = "{queue: {from: bad}}", "{queue: {from: bad}}, {queue: {from: worse}}"
	const more = "jobs: {type: queue}, more: {type: queue"
	for _, c := range []struct {
		name, uses, triggers, resources, secrets string
		qualified                                bool
	}{
		{"a secret has the name of the only queue", "key", ask, "jobs: {type: queue}", "name: QUEUE_URL", true},
		{"a secret has a name of its own", "key", ask, "jobs: {type: queue}", "name: OTHER", false},
		{"a secret that the entry does not use", "", ask, "jobs: {type: queue}", "name: QUEUE_URL", false},
		{"a secret has the name that says which engine", "key", ask, "jobs: {type: queue}", "name: CARAVAN_QUEUE_BACKEND", true},
		{"a detail of a database has the name", "db", ask, "jobs: {type: queue}, db: {type: db.sql, settings: {host: QUEUE_URL}}", "name: OTHER", true},
		{"no queue is there", "key", ask, "c: {type: cache}", "name: QUEUE_URL", false},
		{"the entry uses the only queue", "jobs", ask, "jobs: {type: queue}", "name: OTHER", false},
		{"the entry uses one of two queues", "jobs", ask, more + "}", "name: OTHER", false},
		{"the other queue has the name of the one it uses", "jobs", ask, more + ", settings: {url: JOBS_URL}}", "name: OTHER", true},
		{"two questions and two queues with one name", "", twice, "one: {type: queue, settings: {url: SAME}}, two: {type: queue, settings: {url: SAME}}", "name: OTHER", true},
		{"two questions and two queues with two names", "", twice, "one: {type: queue, settings: {url: ONE_NAME}}, two: {type: queue, settings: {url: TWO_NAME}}", "name: OTHER", false},
		{"one question and two queues with one name", "", ask, "one: {type: queue, settings: {url: SAME}}, two: {type: queue, settings: {url: SAME}}", "name: OTHER", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := fmt.Sprintf("name: s\nentries: {api: {uses: [%s], triggers: [%s]}}\nresources: {bad: {type: kv}, worse: {type: kv}, %s}\nsecrets: {key: {from: env, %s}}\n%s", c.uses, c.triggers, c.resources, c.secrets, apiPlaced)
			if formerPlan(text) == nil {
				t.Fatal("the old parser refuses the file")
			}
			s := checked(t, text)
			questions := 0
			for i, f := range s.found {
				if f.row.id != "queue-from" {
					continue
				}
				questions++
				hint := s.told[i].hint()
				if len(s.told[i].offers) != 2 || !strings.Contains(hint, `name a resource with the type "queue"`) {
					t.Errorf("the question is not asked as before: %s", hint)
				}
				if at := strings.Index(hint, compareNames); at >= 0 != c.qualified {
					t.Errorf("qualified %v, want %v: %s", at >= 0, c.qualified, hint)
				} else if at >= 0 && at < strings.Index(hint, "remove the trigger") {
					t.Errorf("the words do not follow the offers: %s", hint)
				}
			}
			if want := strings.Count(c.triggers, "queue"); questions != want {
				t.Errorf("%d questions, want %d", questions, want)
			}
		})
	}
}

// Where two entries have the path of a wagon, the finding lists both. An author who names the
// second one, before, between or after the other offers, comes to one file.
func TestOriginOfTheSecondEntryOfAPath(t *testing.T) {
	const wagon = "wagon-path dropped /seams/W/path"
	for _, c := range []struct{ name, web string }{
		{"nothing meets what the wagon uses", "tok"},
		{"the second entry has a secret that asks for the name", "tok, key"},
	} {
		text := "name: s\nentries: {api: {uses: [key]}, web: {path: w, uses: [" + c.web + "], triggers: [{http: {path: /x}}]}, job: {path: w}}\nresources: {c: {type: cache}}\n" +
			"secrets: {key: {from: env, path: REDIS_URL}, tok: {from: env, path: TOKEN}}\nseams: {W: {path: w, uses: [c]}}\n" +
			"targets: {dev: {runtime: docker-compose, entries: {api: container, web: container, job: container}}}\n"
		if formerPlan(text) == nil {
			t.Errorf("%s: the old parser refuses the file", c.name)
		}
		first := checked(t, text)
		wants(t, told(t, first, wagon), c.name, 1, []string{`"job" and "web"`}, []string{`"api"`})
		ends, seen, answers := map[string]bool{}, map[string]bool{}, map[int]bool{}
		var walk func(s step, depth int)
		walk = func(s step, depth int) {
			now := textOfTree(t, inValue(s.tree))
			if seen[now] {
				return
			}
			seen[now] = true
			done := true
			for i, f := range s.found {
				for _, o := range s.told[i].offers[:min(1, len(s.told[i].offers))] {
					edits := slices.Clone(o.edits)
					if label(f) == wagon {
						answers[depth] = true
						for k, e := range edits {
							if e.Choose {
								edits[k] = e.With("web")
							}
						}
					} else if slices.ContainsFunc(edits, func(e edit.Edit) bool { return e.Choose }) {
						t.Fatalf("%s: %s asks", c.name, label(f))
					}
					done = false
					after := s.next(t, edits)
					if worse := worsened(originsOf(t, s.tree), originsOf(t, after.tree)); len(worse) > 0 {
						t.Errorf("%s: %s brings %q", c.name, label(f), worse)
					}
					walk(after, depth+1)
				}
			}
			if done {
				ends[now] = true
				if provider := mapOf(mapOf(mapOf(s.tree)["seams"])["W"])["provider"]; !reflect.DeepEqual(provider, any("web")) {
					t.Errorf("%s: the provider is %v at the end", c.name, provider)
				}
			}
		}
		walk(first, 0)
		if len(ends) != 1 {
			t.Errorf("%s: %d ends:\n%s", c.name, len(ends), strings.Join(sortedKeys(ends), "\n"))
		}
		if len(answers) < 2 {
			t.Errorf("%s: the answer is given after %v offers only", c.name, answers)
		}
	}
}
