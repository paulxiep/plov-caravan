package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// adviceOf is what the row of a finding says where an edit reaches no further.
func adviceOf(f *file, h hit) advice {
	if f.changeOf(h).further {
		return advice{}
	}
	a := h.row.advise(f, h)
	for i := range a.offers {
		a.offers[i].number = i
	}
	return a
}

// alone is the hint that a finding has when nothing else is found.
func alone(f *file, h hit) string {
	c := f.changeOf(h)
	v := f.byItself(c)
	for i := range c.offers {
		v.left = append(v.left, i)
	}
	return f.say(h, v, shown)
}

// saying is a counsel that says some words, for what a public answer is held to.
func saying(words string) counsel {
	return counsel{f: &file{work: unlimited()}, hit: hit{row: &row{advise: func(*file, hit) advice { return tell(words) }}}}
}

// told returns what the finding with a label says to do.
func told(t testing.TB, s step, want string) counsel {
	t.Helper()
	for i, f := range s.found {
		if label(f) == want {
			return s.told[i]
		}
	}
	t.Fatalf("no finding %q among %q", want, labels(s.found))
	return counsel{}
}

func wants(t testing.TB, c counsel, name string, offers int, says, never []string) {
	t.Helper()
	if len(c.offers) != offers {
		t.Errorf("%s: %d offers, want %d: %s", name, len(c.offers), offers, c.hint())
	}
	for _, words := range says {
		if !strings.Contains(c.hint(), words) {
			t.Errorf("%s: the hint does not say %q: %s", name, words, c.hint())
		}
	}
	for _, words := range never {
		if strings.Contains(c.hint(), words) {
			t.Errorf("%s: the hint says %q: %s", name, words, c.hint())
		}
	}
}

// An edit of a value whose spelling the tree does not keep is told in words, and the file
// edited by them names the database that the old format named.
func TestEditInWords(t *testing.T) {
	for _, written := range []string{"42", "0x2a", "true"} {
		text := "name: shop\nentries: {api: {}}\ntargets: {dev: {runtime: docker-compose}}\nresources:\n  db:\n    type: db.sql\n    dbname: " + written + "\n"
		s := checked(t, text)
		c := told(t, s, "database-name renamed /resources/db/dbname")
		wants(t, c, written, 1, []string{`rename "dbname" to "database" and put its value in quotes`}, []string{written, "42"})
		if len(s.found) != 1 {
			t.Errorf("%s: found %q", written, labels(s.found))
		}
		byHand := "caravan: \"0.1\"\n" + strings.Replace(text, "dbname: "+written, `database: "`+written+`"`, 1)
		got, found := load.Definition("caravan.yaml", []byte(byHand))
		if len(found) > 0 {
			t.Errorf("%s: the edited file does not load:\n%s", written, found.Text())
		} else if name := got.Definition.Resources["db"].Database; name == nil || *name != written {
			t.Errorf("%s: the database is %v", written, name)
		}
	}
}

func TestNullNameInWords(t *testing.T) {
	for _, written := range []string{"dbname:", "dbname: null", "dbname: ~"} {
		s := checked(t, "resources:\n  db:\n    type: db.sql\n    "+written+"\n")
		wants(t, told(t, s, "database-name renamed /resources/db/dbname"), written, 1, []string{`remove "dbname"`}, []string{"keep"})
		notice := told(t, s, "database-name-null default-changed /resources/db")
		wants(t, notice, written, 1, []string{`state "database"`}, []string{"keep"})
		for _, f := range s.found {
			if f.row.id == "database-name-null" && !strings.Contains(f.diagnostic.Message, "is not known") {
				t.Errorf("%s: %s", written, f.diagnostic.Message)
			}
		}
	}
}

func TestNameBesideAnother(t *testing.T) {
	for both, offers := range map[string]int{
		"dbname: marker, database: marked": 2,
		"dbname: marker, database: 4242":   1, // "database" takes text, so that one cannot be kept
		"dbname: 4242, database: marked":   2,
	} {
		s := checked(t, "resources: {db: {type: db.sql, "+both+"}}")
		c := told(t, s, "database-name renamed /resources/db/dbname")
		wants(t, c, both, offers, []string{"decide which holds"}, []string{"marke", "4242"})
		if strings.Contains(c.hint(), `to keep "database"`) != (offers == 2) {
			t.Errorf("%s: %s", both, c.hint())
		}
		if !c.asks {
			t.Errorf("%s: nothing is asked", both)
		}
	}
}

// At text that may be read in more than one place the constraint stands alone.
func TestWordsAtSharedText(t *testing.T) {
	for _, member := range []string{"dbname: 42", "dbname: 0x2a", "dbname: true", "dbname:", "dbname: marker\n    database: marked", "dbname: marker\n    database: 4242"} {
		s := checked(t, "resources:\n  db: &x\n    type: db.sql\n    "+member+"\n  two: *x\n")
		for i, f := range s.found {
			if f.row.id != "database-name" {
				continue
			}
			wants(t, s.told[i], member, 0, []string{`"database" is the name of a database, and is text`, "may reach further"}, []string{"rename", "remove", "42", "0x2a", "marke"})
		}
	}
}

// The cases of a setting name that two sources would give to one entry, each beside the
// same file without the clash.
func TestOwnerOfAName(t *testing.T) {
	const orders = "shared-type-name default-changed /resources/orders"
	const databases = "orders: {type: db.sql, database: a}, old: {type: db.sql, database: b}"
	const cache = "hits: {type: cache, settings: {url: DATABASE_URL}}"
	clash := []string{"one setting name", `the resource "hits"`, `from the resource "orders"`, `the entry "api"`, "decide which"}
	never := []string{"state under", "target"}
	for _, c := range []struct {
		name, text, finding string
		offers              int
		says, never         []string
	}{
		{"a cache owns the name", "{entries: {api: {uses: [orders, hits]}}, resources: {" + databases + ", " + cache + "}}", orders, 0, clash, never},
		{"the cache is used by another entry", "{entries: {api: {uses: [orders]}, web: {uses: [hits]}}, resources: {" + databases + ", " + cache + "}}", orders, 1, []string{`"url" as "DATABASE_URL"`}, nil},
		{"both entries are on one target", "{entries: {api: {uses: [orders]}, web: {uses: [hits]}}, resources: {" + databases + ", " + cache + "}, targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}}", orders, 1, []string{`"url" as "DATABASE_URL"`}, nil},
		{"one target leaves the entry out", "{entries: {api: {uses: [orders, hits]}, web: {}}, resources: {" + databases + ", " + cache + "}, targets: {p: {runtime: aws, entries: {web: container}}, q: {runtime: aws, entries: {api: container}}}}", orders, 0, clash, never},
		{"one entry on both databases", "{entries: {a: {uses: [orders]}, b: {uses: [orders, old]}, c: {uses: [old]}}, resources: {" + databases + "}}", orders, 0, []string{`"b"`, "decide"}, nil},
		{"one entry on both, for the other database", "{entries: {a: {uses: [orders]}, b: {uses: [orders, old]}, c: {uses: [old]}}, resources: {" + databases + "}}", "shared-type-name default-changed /resources/old", 0, []string{`"b"`, "decide"}, nil},
		{"the queue of a trigger owns the name", "{entries: {api: {uses: [orders], triggers: [{queue: {from: jobs}}]}}, resources: {" + databases + ", jobs: {type: queue, settings: {url: DATABASE_URL}}}}", orders, 0, []string{`from the resource "jobs"`, "decide"}, never},
		{"the queue of a trigger has its own name", "{entries: {api: {uses: [orders], triggers: [{queue: {from: jobs}}]}}, resources: {" + databases + ", jobs: {type: queue}}}", orders, 1, nil, nil},
		{"a queue that is used and has a trigger counts once", "{entries: {api: {uses: [jobs], triggers: [{queue: {from: jobs}}]}}, resources: {jobs: {type: queue}, more: {type: queue}}}", "shared-type-name default-changed /resources/jobs", 1, nil, nil},
		{"a secret has the name", "{entries: {api: {uses: [orders, key]}}, resources: {" + databases + "}, secrets: {key: {name: DATABASE_URL}}}", orders, 0, []string{`from the secret "key"`}, never},
		{"a secret has it by its id", "{entries: {api: {uses: [orders, database-url]}}, resources: {" + databases + "}, secrets: {database-url: {}}}", orders, 0, []string{`from the secret "database-url"`}, never},
		{"a secret would get it as well", "{entries: {api: {uses: [orders, key]}}, resources: {" + databases + "}, secrets: {key: {path: DATABASE_URL}}}", orders, 0, []string{`from the secret "key"`}, never},
		{"the secret of that file, for which nothing speaks either", "{entries: {api: {uses: [orders, key]}}, resources: {" + databases + "}, secrets: {key: {path: DATABASE_URL}}}", "secret-path-environment renamed /secrets/key/path", 0, []string{`from the resource "orders"`, "decide which of them the code reads under that name"}, []string{"rename"}},
		{"a secret beside the only database", "{entries: {api: {uses: [db, key]}}, resources: {db: {type: db.sql, database: a}}, secrets: {key: {path: DATABASE_URL}}}", "secret-path-environment renamed /secrets/key/path", 0, []string{`from the resource "db"`}, []string{"rename", "DATABASE_URL"}},
		{"a secret that another entry uses", "{entries: {api: {uses: [db]}, web: {uses: [key]}}, resources: {db: {type: db.sql, database: a}}, secrets: {key: {path: DATABASE_URL}}}", "secret-path-environment renamed /secrets/key/path", 1, nil, nil},
		{"a secret that has the name now, and is to get another", "{entries: {api: {uses: [orders, database-url]}}, resources: {" + databases + "}, secrets: {database-url: {path: OTHER}}}", orders, 0, []string{`the secret "database-url"`, "have to be changed together"}, []string{"state under", "decide which of them"}},
		{"a queue beside another one that is open", "{entries: {api: {uses: [b]}, web: {}}, resources: {b: {type: queue}, e: {type: queue}}, seams: {Render: {uses: [e]}}, targets: {dev: {runtime: docker-compose, entries: {api: batch}}}}", "entry-batch not-carried /targets/dev/entries/api", 1, nil, nil},
		{"the selector of the queues", "{entries: {api: {uses: [jobs, key]}}, resources: {jobs: {type: queue}}, secrets: {key: {path: CARAVAN_QUEUE_BACKEND}}}", "secret-path-environment renamed /secrets/key/path", 0, []string{`what engine "queue" has`}, nil},
		{"the key of a local bucket", "{entries: {api: {uses: [files, key]}}, resources: {files: {type: bucket}}, secrets: {key: {path: AWS_ACCESS_KEY_ID}}}", "secret-path-environment renamed /secrets/key/path", 0, []string{`from the resource "files"`}, nil},
		{"a managed bucket has no key", "{entries: {api: {uses: [files, key]}}, resources: {files: {type: bucket, composition: cloud-managed}}, secrets: {key: {path: AWS_ACCESS_KEY_ID}}}", "secret-path-environment renamed /secrets/key/path", 1, nil, nil},
		{"names that cannot be read", "{entries: {api: {uses: [orders, hits]}}, resources: {" + databases + ", hits: {type: cache, settings: 5}}}", orders, 0, []string{`the resource "hits"`, "in a form that can be read", "correct it first"}, []string{"state under"}},
		{"a use that brings the name", "{entries: {api: {path: a, uses: [orders]}}, seams: {Render: {uses: [hits]}}, resources: {orders: {type: db.sql, database: a}, " + cache + "}}", "wagon-uses dropped /seams/Render/uses", 0, append([]string{`"uses" of the provider`}, clash...), []string{"remove", "target"}},
		{"a use that brings another", "{entries: {api: {path: a, uses: [orders]}}, seams: {Render: {uses: [hits]}}, resources: {orders: {type: db.sql, database: a}, hits: {type: cache}}}", "wagon-uses dropped /seams/Render/uses", 1, nil, nil},
		{"an entry that has a name twice as it is", "{entries: {api: {uses: [orders, hits]}, web: {}}, resources: {orders: {type: db.sql, database: a}, " + cache + "}, targets: {dev: {runtime: docker-compose, entries: {web: container}}}}", "entry-left-out default-changed /targets/dev/entries", 0, clash, []string{"list it"}},
		{"a use that brings another of the type", "{entries: {api: {path: a, uses: [orders]}}, seams: {Render: {uses: [old]}}, resources: {" + databases + "}}", orders, 0, []string{`the entry "api"`, `the resource "old"`, "decide which", "under the old name"}, []string{"state under"}},
		{"what brings it is still offered", "{entries: {api: {path: a, uses: [orders]}}, seams: {Render: {uses: [old]}}, resources: {" + databases + "}}", "wagon-uses dropped /seams/Render/uses", 1, nil, nil},
		{"a use that brings another queue", "{entries: {api: {uses: [jobs]}}, resources: {jobs: {type: queue}, q: {type: queue}}, seams: {Embed: {uses: [q]}}}", "shared-type-name default-changed /resources/jobs", 0, []string{`the resource "q"`, "under the old name"}, nil},
		{"a use that brings another to an entry elsewhere", "{entries: {api: {path: a, uses: [orders]}, web: {path: w}}, seams: {Render: {path: w, uses: [old]}}, resources: {" + databases + "}}", orders, 1, nil, nil},
		{"the queue of a trigger beside one in use", "{entries: {api: {uses: [q], triggers: [{queue: {from: jobs}}]}, web: {uses: [jobs]}}, resources: {jobs: {type: queue}, q: {type: queue}}}", "shared-type-name default-changed /resources/jobs", 0, []string{`the entry "api"`, "decide which of them the code reads under that name"}, nil},
		{"another of the type for an entry not known yet", "{entries: {api: {uses: [orders]}, web: {}}, seams: {Render: {uses: [old]}}, resources: {" + databases + "}}", orders, 0, []string{`depends on "uses" of a wagon`}, []string{"state under"}},
		{"the same for an entry not known yet, beside another in use", "{entries: {api: {uses: [orders]}, web: {uses: [old]}}, seams: {Render: {uses: [orders]}}, resources: {" + databases + "}}", orders, 0, []string{`depends on "uses" of a wagon`}, []string{"state under"}},
		{"the same for an entry not known yet, alone in use", "{entries: {api: {uses: [orders]}, web: {}}, seams: {Render: {uses: [orders]}}, resources: {" + databases + "}}", orders, 1, nil, nil},
		{"one of another type for an entry not known yet", "{entries: {api: {uses: [orders]}, web: {}}, seams: {Render: {uses: [jobs]}}, resources: {" + databases + ", jobs: {type: queue}}}", orders, 1, nil, nil},
		{"the name itself for an entry not known yet", "{entries: {api: {uses: [orders]}, web: {}}, seams: {Render: {uses: [hits]}}, resources: {" + databases + ", " + cache + "}}", orders, 0, []string{`depends on "uses" of a wagon`}, []string{"state under"}},
		{"a use of a refused id", "{entries: {api: {path: a, uses: [db]}}, seams: {Render: {uses: [KEY]}}, resources: {db: {type: db.sql, database: a}}, secrets: {KEY: {name: K}}}", "wagon-uses dropped /seams/Render/uses", 0, []string{"correct the id first"}, []string{"KEY"}},
		{"the first use, of a refused id", "{entries: {api: {path: a}}, seams: {Render: {uses: [KEY]}}, secrets: {KEY: {name: K}}}", "wagon-uses dropped /seams/Render/uses", 0, []string{"correct the id first"}, nil},
		{"an entry of a refused id that a target leaves out", "{entries: {Api: {uses: [db]}, web: {}}, resources: {db: {type: db.sql, database: a}}, targets: {dev: {runtime: docker-compose, entries: {web: container}}}}", "entry-left-out default-changed /targets/dev/entries", 0, []string{"correct the id first"}, []string{"list it"}},
		{"a name that the author chooses", "{secrets: {key: {path: prod/key}}}", "secret-path-environment renamed /secrets/key/path", 1, []string{"nothing else gives"}, nil},
	} {
		wants(t, told(t, checked(t, c.text), c.finding), c.name, c.offers, c.says, c.never)
	}
	// What every target leaves out gets no setting, and so has lost no name.
	if s := checked(t, "{entries: {api: {uses: [orders, hits]}, web: {}}, resources: {"+databases+", "+cache+"}, targets: {p: {runtime: aws, entries: {web: container}}}}"); len(s.found) > 0 {
		t.Errorf("every target leaves the entry out: %q", labels(s.found))
	}
}

// Where a wagon's path becomes "provider", the entries that call it are listed by the same
// edit. Half of it leaves a finding that names the other half.
func TestProviderWithItsCallers(t *testing.T) {
	s := checked(t, "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: a}}}")
	c := told(t, s, "wagon-path dropped /seams/Render/path")
	wants(t, c, "path", 1, []string{`"provider"`, `"callers"`}, nil)
	var places []string
	for _, e := range c.offers[0].edits {
		places = append(places, e.Pointer)
	}
	if want := []string{"/seams/Render/path", "/seams/Render/provider", "/seams/Render/callers"}; !slices.Equal(places, want) {
		t.Fatalf("one offer writes %q", places)
	}
	half := s.next(t, c.offers[0].edits[:1])
	if got := labels(half.found); !slices.Equal(got, []string{"wagon-provider changed /seams/Render"}) || !strings.Contains(half.told[0].hint(), `"provider"`) {
		t.Errorf("after half of the edit: %q", got)
	}
	if whole := s.next(t, c.offers[0].edits); len(whole.found) > 0 {
		t.Errorf("after the edit: %q", labels(whole.found))
	}
}

// made is a meeting of findings that have one offer each, for what no two rows do today.
func made(t *testing.T, text string, offers ...offer) *meeting {
	t.Helper()
	m := &meeting{f: fileOf(t, text)}
	for _, o := range offers {
		a := do(o)
		a.tells = true
		m.hits = append(m.hits, hit{row: &row{code: diag.FateChanged, at: "/resources/*/type", rule: "the rule", advise: func(*file, hit) advice { return a }}})
	}
	return m
}

func TestOnePlaceWrittenTwice(t *testing.T) {
	const text = "{entries: {api: {triggers: [{http: {}}]}, web: null}, resources: {db: {type: cache}}}"
	at := "/resources/db/variant"
	for _, c := range []struct {
		name   string
		offers []offer
		held   int
	}{
		{"two values", []offer{offering("a", set(at, "redis")), offering("b", set(at, "valkey"))}, 2},
		{"one value", []offer{offering("a", set(at, "redis")), offering("b", set(at, "redis"))}, 0},
		{"a value and a choice", []offer{offering("a", set(at, "redis")), offering("b", chosen(at))}, 2},
		{"a value and its removal", []offer{offering("a", set("/resources/db/type", "kv")), offering("b", remove("/resources/db/type"))}, 2},
		{"two removals", []offer{offering("a", remove("/resources/db")), offering("b", remove("/resources/db"))}, 0},
		{"a value in what goes", []offer{offering("a", set(at, "redis")), offering("b", remove("/resources/db"))}, 1},
		{"two lists", []offer{offering("a", set("/entries/api/uses", []any{"x"})), offering("b", set("/entries/api/uses", []any{"y"}))}, 0},
		{"two places", []offer{offering("a", set(at, "redis")), offering("b", set("/resources/db/version", "8"))}, 0},
		{"a name of what goes", []offer{offering("a", edit.Edit{Action: edit.Add, Pointer: "/entries/api/uses", Value: "db"}), offering("b", remove("/resources/db"))}, 1},
		{"a list with a name of what goes", []offer{offering("a", set("/entries/api/uses", []any{"x", "db"})), offering("b", remove("/resources/db"))}, 1},
		{"a placement of what goes", []offer{offering("a", set("/targets/t/composition/db", "oss-local")), offering("b", remove("/resources/db"))}, 1},
		{"a value in what holds nothing", []offer{offering("a", set("/entries/web/path", "x"))}, 1},
		{"a value in what the offer writes", []offer{offering("a", set("/entries/web", map[string]any{}), set("/entries/web/path", "x"))}, 0},
		{"a name of what stays", []offer{offering("a", edit.Edit{Action: edit.Add, Pointer: "/entries/api/uses", Value: "x"}), offering("b", remove("/resources/db"))}, 0},
	} {
		m := made(t, text, c.offers...)
		got, held := m.f.meet(m.hits), 0
		for _, told := range got {
			if len(told.offers) > 0 {
				continue
			}
			held++
			if !told.asks || !strings.HasSuffix(told.hint(), "; the rule") {
				t.Errorf("%s: %q", c.name, told.hint())
			}
		}
		if held != c.held {
			t.Errorf("%s: %d are withheld, want %d", c.name, held, c.held)
		}
	}
}

func TestAValueThatIsNotTaken(t *testing.T) {
	for text, value := range map[string]edit.Edit{
		"":              set("/resources/db/variant", "redis"),
		"a word":        set("/resources/db/variant", "oracle"),
		"text in a map": set("/resources/db/settings", map[string]any{"url": "lower"}),
	} {
		m := made(t, "{resources: {db: {type: cache}}}", offering("a", value))
		if got := m.f.meet(m.hits)[0]; (len(got.offers) == 1) != (text == "") || got.asks != (text != "") {
			t.Errorf("%s: %s", text, got.hint())
		}
	}
}

// Offers that together leave a trigger, or what a target states, with nothing are one.
func TestNothingIsLeft(t *testing.T) {
	for _, c := range []struct{ name, text, gone, kept string }{
		{"a trigger", "{entries: {api: {triggers: [{tick: 1, tock: 2}, {http: {}}]}}}", `with it the trigger`, `{"entries":{"api":{"triggers":[{"http":{}}]}}}`},
		{"a trigger with one that stays", "{entries: {api: {triggers: [{tick: 1, http: {}}]}}}", "", `{"entries":{"api":{"triggers":[{"http":{}}]}}}`},
		{"what a target states", "{targets: {dev: {composition: {q: {mode: by-id, size: 1}}}}}", "with it all that the target states", `{"targets":{"dev":{"composition":{}}}}`},
		{"a mode that stays", "{targets: {dev: {composition: {q: {mode: oss-local, size: 1}}}}}", "", `{"targets":{"dev":{"composition":{"q":{"mode":"oss-local"}}}}}`},
	} {
		s := checked(t, c.text)
		for i := range s.found {
			if got := s.told[i].hint(); c.gone != "" && !strings.Contains(got, c.gone) || c.gone == "" && strings.Contains(got, "with it") {
				t.Errorf("%s: %s", c.name, got)
			}
		}
		if after, _ := s.atOnce(t, 0); textOfTree(t, after.tree) != c.kept {
			t.Errorf("%s: left is %s", c.name, textOfTree(t, after.tree))
		}
	}
}

// Advice that rests on what another finding asks to change waits for that.
func TestOrder(t *testing.T) {
	const path, kind = "secret-path-store renamed /secrets/key/path", "override-kind renamed /targets/dev/composition/q/kind"
	for _, c := range []struct {
		name, text, finding string
		offers              int
		says                []string
	}{
		{"where a secret is from", "{secrets: {key: {from: vault, path: a/b}}}", path, 0, []string{`settle "from" of the secret first`}},
		{"the same with a source", "{secrets: {key: {from: store, path: a/b}}}", path, 1, nil},
		{"who provides a queue", "{resources: {q: {type: queue, composition: by-id}}, targets: {dev: {runtime: docker-compose, default_composition: cloud-managed, composition: {q: {kind: rabbitmq}}}}}", kind, 0, []string{`"composition" of the resource`}},
		{"the same where nothing changes", "{resources: {q: {type: queue, composition: by-id}}, targets: {dev: {runtime: docker-compose, composition: {q: {kind: rabbitmq}}}}}", kind, 1, nil},
		{"who provides on a target", "{entries: {api: {uses: [files]}}, resources: {files: {type: bucket}, more: {type: bucket}}, targets: {dev: {runtime: docker-compose, default_composition: by-id}}}", "shared-type-name default-changed /resources/files", 0, []string{`"default_composition" of the target`}},
		{"the same with a composition", "{entries: {api: {uses: [files]}}, resources: {files: {type: bucket}, more: {type: bucket}}, targets: {dev: {runtime: docker-compose, default_composition: oss-local}}}", "shared-type-name default-changed /resources/files", 1, nil},
		{"which entry implements a wagon", "{entries: {api: {path: a}, web: {path: w}}, resources: {files: {type: bucket}}, seams: {Render: {path: a, provider: web, uses: [files]}}}", "wagon-uses dropped /seams/Render/uses", 0, []string{`"path" of the wagon`}},
		{"the same where one entry does", "{entries: {api: {path: a}, web: {path: w}}, resources: {files: {type: bucket}}, seams: {Render: {path: a, uses: [files]}}}", "wagon-uses dropped /seams/Render/uses", 1, nil},
	} {
		wants(t, told(t, checked(t, c.text), c.finding), c.name, c.offers, c.says, nil)
	}
}

// A withheld offer prints no value of the file.
func TestWithheldPrintsNoValue(t *testing.T) {
	for _, text := range []string{
		"{entries: {api: {uses: [a, b]}}, secrets: {a: {path: MARKER_ONE}, b: {path: MARKER_ONE}}}",
		"{entries: {api: {uses: [a, b]}}, secrets: {a: {path: MARKER_ONE}, b: {name: MARKER_ONE}}}",
		"{secrets: {key: {from: MARKER_ONE, path: MARKER_ONE}}}",
	} {
		withheld := 0
		for _, c := range checked(t, text).told {
			if strings.Contains(c.hint(), "MARKER") {
				t.Errorf("%s: %s", text, c.hint())
			}
			if len(c.offers) == 0 {
				withheld++
			}
		}
		if withheld == 0 {
			t.Errorf("%s: nothing is withheld", text)
		}
	}
}

// The check runs before the list is cut: an offer that is shown is withheld for one whose
// finding is not.
func TestMeetsWhatIsCut(t *testing.T) {
	var b strings.Builder
	b.WriteString("entries: {api: {uses: [a, zz]}}\nsecrets:\n  a: {path: SAME}\n")
	for i := range 150 {
		fmt.Fprintf(&b, "  k%03d: {path: K%d}\n", i, i)
	}
	b.WriteString("  zz: {path: SAME}\n")
	found := unversionedOf(t, b.String())
	if noticeIn(found) == "" {
		t.Fatal("nothing is cut")
	}
	for _, d := range found {
		if d.Pointer == "/secrets/zz/path" {
			t.Fatal("the second one is shown")
		}
		if d.Pointer == "/secrets/a/path" && !strings.Contains(d.Hint, `from the secret "zz"`) {
			t.Errorf("the first one says %s", d.Hint)
		}
	}
}

// TestMeetingWork counts the steps for large files in which many offers meet.
func TestMeetingWork(t *testing.T) {
	lines := func(n int, format string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(strings.ReplaceAll(format, "#", decimal(i)))
		}
		return b.String()
	}
	texts := map[string]string{
		"one database in every entry":  "resources: {orders: {type: db.sql, database: a}, old: {type: db.sql, database: b}, hits: {type: cache, settings: {url: DATABASE_URL}}}\nentries:\n" + lines(9000, "  e#: {uses: [orders, hits]}\n"),
		"wagons that share a provider": "entries: {api: {path: a}}\nresources: {files: {type: bucket}}\nseams:\n" + lines(9000, "  W#: {uses: [files], path: a}\n"),
		"secrets from elsewhere":       "secrets:\n" + lines(9000, "  k#: {from: vault, path: a}\n"),
		"by-id on one target":          "targets:\n  dev:\n    runtime: docker-compose\n    default_composition: by-id\n    composition:\n" + lines(9000, "      r#: {mode: by-id, kind: redis}\n"),
		"a trigger in every entry":     "entries:\n" + lines(9000, "  e#: {triggers: [{tick: 1, tock: 1}]}\n"),
		"triggers of one entry":        "entries:\n  api:\n    triggers:\n" + lines(9000, "      - {cron: {path: /a}, http: {}}\n"),
	}
	for _, name := range someOf(sortedKeys(texts)) {
		r := read(t, texts[name])
		w := newWork(maxWork)
		found := unversioned(newFile("f", r.Tree, r.Places, w))
		if w.out || len(found) < 2 {
			t.Errorf("%s: %d findings", name, len(found))
		}
		t.Logf("%s: %d steps", name, maxWork-w.left)
	}
}

// joined keeps to the places of the file as it is written.
func TestJoined(t *testing.T) {
	tree := read(t, "{list: [a, b, c, d], map: {x: 1, y: 2}, more: [p]}").Tree
	for _, c := range []struct {
		name  string
		edits []edit.Edit
		want  string
	}{
		{"items from the end", []edit.Edit{remove("/list/0"), remove("/list/2"), remove("/list/0")}, `{"list":["b","d"],"map":{"x":1,"y":2},"more":["p"]}`},
		{"nothing in what goes", []edit.Edit{set("/map/x", "z"), remove("/map/y"), remove("/map")}, `{"list":["a","b","c","d"],"more":["p"]}`},
		{"one item from two", []edit.Edit{{Action: edit.Add, Pointer: "/more", Value: "q"}, {Action: edit.Add, Pointer: "/more", Value: "q"}}, `{"list":["a","b","c","d"],"map":{"x":1,"y":2},"more":["p","q"]}`},
		{"two lists", []edit.Edit{set("/new", []any{"a", "b"}), set("/new", []any{"b", "c"})}, `{"list":["a","b","c","d"],"map":{"x":1,"y":2},"more":["p"],"new":["a","b","c"]}`},
	} {
		if got := textOfTree(t, applied(t, tree, joined(c.edits))); got != c.want {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// Two offers for one part whose order matters are not both shown.
func TestInAnyOrder(t *testing.T) {
	const text = "{entries: {api: {triggers: [{http: {}}, {queue: {from: q}}], uses: [a, b]}, web: {}}}"
	add := func(pointer string, value any) []edit.Edit {
		return []edit.Edit{{Action: edit.Add, Pointer: pointer, Value: value}}
	}
	list, uses, from := "/entries/api/triggers", "/entries/api/uses", "/entries/api/triggers/1/queue/from"
	many, first := make([][]edit.Edit, 10), []bool{true, false, false, false, false, false, false, false, false, false}
	for i := range many {
		many[i] = add(list, map[string]any{"cron": map[string]any{"path": "/" + decimal(i)}})
	}
	for _, c := range []struct {
		name   string
		offers [][]edit.Edit // each of a finding of its own
		stay   []bool
	}{
		{"a change in what goes", [][]edit.Edit{{chosen(from)}, {remove(list + "/1")}}, []bool{false, true}},
		{"two that go, one in the other", [][]edit.Edit{{remove(from)}, {remove(list + "/1")}}, []bool{true, true}},
		{"one that goes with a change elsewhere", [][]edit.Edit{{remove(from), set("/entries/web/path", "x")}, {remove(list + "/1")}}, []bool{false, true}},
		{"two items at the end", many[:2], first[:2]},
		{"very many", many, first},
		{"very many and one that goes", append(many[:9:9], []edit.Edit{remove(list)}), []bool{false, false, false, false, false, false, false, false, false, true}},
		{"another item that goes", [][]edit.Edit{{chosen(from)}, {remove(list + "/0")}}, []bool{true, true}},
		{"two values", [][]edit.Edit{{set(from, "x")}, {set(from, "y")}}, []bool{true, false}},
		{"one value twice", [][]edit.Edit{{set(from, "x")}, {set(from, "x")}}, []bool{true, true}},
		{"what is used", [][]edit.Edit{add(uses, "c"), add(uses, "d"), add(uses, "c")}, []bool{true, true, true}},
		{"what is used beside an item that goes", [][]edit.Edit{add(uses, "c"), {remove(uses + "/0")}, add(uses, "d")}, []bool{true, true, true}},
		{"the same item that goes and comes", [][]edit.Edit{add(uses, "a"), {remove(uses + "/0")}}, []bool{false, true}},
		{"a list that two begin", [][]edit.Edit{{set("/entries/web/uses", []any{"c"})}, {set("/entries/web/uses", []any{"d", "c"})}}, []bool{true, true}},
	} {
		var changes []change
		for _, edits := range c.offers {
			changes = append(changes, change{offers: []revision{{edits: edits}}})
		}
		m := fileOf(t, text).meeting(make([]hit, len(changes)), changes)
		m.written()
		held := m.inAnyOrder()
		for i, stays := range c.stay {
			if why, waits := held[ref{i, 0}]; waits == stays || waits && why.kind != needsTurn {
				t.Errorf("%s: offer %d is withheld: %+v", c.name, i, why)
			}
		}
	}
	// In a file: the resource goes with the trigger that names it, or another queue is named.
	s := checked(t, "{entries: {api: {triggers: [{queue: {from: ev}}]}}, resources: {ev: {type: stream}, jobs: {type: queue, composition: oss-local}}, targets: {dev: {creds_passthrough: true, default_composition: cloud-managed, runtime: docker-compose}}}")
	wants(t, told(t, s, "queue-from changed /entries/api/triggers/0/queue/from"), "a trigger that may go", 1, []string{"another change at this place", "remove the trigger"}, []string{"name a resource", "jobs"})
}
