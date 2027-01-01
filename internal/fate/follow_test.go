package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// TestWordsAndEdits: what the words of an offer say is what its edits do.
func TestWordsAndEdits(t *testing.T) {
	for _, c := range []struct {
		name, text, finding, says string
		edits                     []string // each one of the offers, by action and pointer
	}{
		{"a null name", "{resources: {db: {type: db.sql, dbname: null}}}", "database-name renamed /resources/db/dbname",
			`remove "dbname", which holds nothing, and state "database" beside it`, []string{"remove /resources/db/dbname", "choose /resources/db/database"}},
		{"a stream", "{entries: {api: {triggers: [{stream: {}}]}}}", "trigger-stream not-carried /entries/api/triggers/0/stream",
			"remove the trigger:", []string{"remove /entries/api/triggers/0"}},
		{"a stream beside a kind, written first", "{entries: {api: {triggers: [{stream: {}, http: {}}]}}}", "trigger-stream not-carried /entries/api/triggers/0/stream",
			"a trigger with several keys, which is reported as well: settle that first", nil},
		{"a stream beside a key that is no kind", "{entries: {api: {triggers: [{stream: {}, tick: 1}]}}}", "trigger-stream not-carried /entries/api/triggers/0/stream",
			"remove the trigger:", []string{"remove /entries/api/triggers/0"}},
		{"a store with an empty path", "{secrets: {key: {from: store, path: ''}}}", "secret-path-store renamed /secrets/key/path",
			`remove "path", which holds nothing, and state "id", the entry of the store`, []string{"remove /secrets/key/path", "choose /secrets/key/id"}},
		{"another source", "{secrets: {key: {from: vault}}}", "secret-from not-carried /secrets/key/from",
			`with its entry there under "id"`, []string{"set /secrets/key/from", "set /secrets/key/from", "choose /secrets/key/id"}},
		{"another source with an empty path", "{secrets: {key: {from: vault, path: ''}}}", "secret-from not-carried /secrets/key/from",
			`with its entry there under "id"`, []string{"set /secrets/key/from", "set /secrets/key/from", "choose /secrets/key/id"}},
		{"another source with an id", "{secrets: {key: {from: vault, id: a}}}", "secret-from not-carried /secrets/key/from",
			"secret store", []string{"set /secrets/key/from", "set /secrets/key/from"}},
		{"by-id alone", "{targets: {dev: {composition: {q: {mode: by-id}}}}}", "override-mode-by-id not-carried /targets/dev/composition/q/mode",
			`remove what this target states for the resource, which is "mode" alone`, []string{"remove /targets/dev/composition/q"}},
		{"by-id beside another key", "{targets: {dev: {composition: {q: {mode: by-id, variant: redis}}}}}", "override-mode-by-id not-carried /targets/dev/composition/q/mode",
			"remove it:", []string{"remove /targets/dev/composition/q/mode"}},
		{"an empty kind alone", "{targets: {dev: {composition: {q: {kind: null}}}}}", "override-kind renamed /targets/dev/composition/q/kind",
			`remove what this target states for the resource, which is "kind" alone`, []string{"remove /targets/dev/composition/q"}},
		{"an unknown key alone on a target", "{targets: {dev: {composition: {q: {size: 1}}}}}", "unknown-key unknown-key /targets/dev/composition/q/size",
			"remove what this target states for the resource, which is this key alone", []string{"remove /targets/dev/composition/q"}},
		{"an unknown key alone in a trigger", "{entries: {api: {triggers: [{tick: 1}]}}}", "unknown-key unknown-key /entries/api/triggers/0/tick",
			"remove the trigger, which is this key alone", []string{"remove /entries/api/triggers/0"}},
	} {
		counsel := told(t, checked(t, c.text), c.finding)
		if !strings.Contains(counsel.hint(), c.says) {
			t.Errorf("%s: %q does not say %q", c.name, counsel.hint(), c.says)
		}
		var edits []string
		for _, o := range counsel.offers {
			for _, e := range o.edits {
				what := map[edit.Action]string{edit.Set: "set ", edit.Remove: "remove ", edit.Add: "add "}[e.Action]
				if e.Choose {
					what = "choose "
				}
				edits = append(edits, what+e.Pointer)
			}
		}
		if !slices.Equal(edits, c.edits) {
			t.Errorf("%s: the edits are %q, want %q", c.name, edits, c.edits)
		}
	}
}

// Which of several triggers stays is one question, however many there are.
func TestWhichTriggerStays(t *testing.T) {
	for list, offers := range map[string][]int{
		"{http: {port: 1}}, {http: {port: 2}}":                    {2},
		"{http: {port: 1}}, {http: {port: 1}}, {http: {port: 2}}": {1, 2},
		"{http: {port: 1}}, {http: {port: 2}}, {http: {port: 3}}": {0, 0},
		"{http: {port: 1}}, {http: {port: 2}}, {http: {port: 1}}": {0, 1},
	} {
		s := checked(t, "{entries: {api: {triggers: ["+list+"]}}}")
		var got []int
		for _, c := range s.told {
			got = append(got, len(c.offers))
		}
		if !slices.Equal(got, offers) {
			t.Errorf("%s: %d offers, want %d", list, got, offers)
		}
		if offers[0] == 0 {
			wants(t, s.told[0], list, 0, []string{"trigger 1 of the entry and 2 later ones", "decide which of them stays"}, nil)
			continue
		}
		for number := range 2 {
			after, _ := s.atOnce(t, number)
			if left := listOf(mapOf(mapOf(mapOf(after.tree)["entries"])["api"])["triggers"]); len(left) != 1 {
				t.Errorf("%s, offer %d: %v is left", list, number, left)
			}
		}
	}
	// The path goes, so two that differ by it alone ask which stays, and either will do.
	for list, offers := range map[string]int{
		"{http: {path: /a}}, {http: {}}":                 1,
		"{http: {path: /a}}, {http: {path: /b}}":         1,
		"{http: {path: /a, port: 1}}, {http: {port: 2}}": 2,
		"{http: {path: /a}}, {http: {path: /a}}":         1,
	} {
		s := checked(t, "{entries: {api: {triggers: ["+list+"]}}}")
		for i, f := range s.found {
			if !strings.HasPrefix(f.row.id, "http-repeated") {
				continue
			}
			var says []string
			if offers == 1 && !strings.HasSuffix(list, "{path: /a}}") {
				says = []string{"which of the two stays?", `differ by "path" alone`}
			}
			wants(t, s.told[i], list, offers, says, nil)
		}
	}
}

// A wagon that names its provider is one of this format, and nothing changes for it.
func TestMigratedWagonIsNotAnOldOne(t *testing.T) {
	const notice = "entries-default-compose default-changed /targets/dev"
	for wagon, there := range map[string]bool{"{}": true, "{path: a}": true, "{path: ''}": true, "{provider: api}": false, "{path: a, provider: api}": true} {
		s := checked(t, "{entries: {api: {path: a}}, seams: {Render: "+wagon+"}, targets: {dev: {runtime: docker-compose}}}")
		if got := slices.Contains(labels(s.found), notice); got != there {
			t.Errorf("%s: %q", wagon, labels(s.found))
		}
		if after, _ := s.atOnce(t, 0); strings.Contains(wagon, "path: a") && len(after.found) > 0 {
			t.Errorf("%s: once it is followed, %q", wagon, labels(after.found))
		}
	}
}

// The old format read the key of a trigger that is written first. What an entry got by a
// trigger is what was read of it, and nothing where the text does not show which it was.
func TestTriggerThatWasRead(t *testing.T) {
	for item, bound := range map[string]bool{
		"{queue: {from: jobs}}":                 true,
		"{queue: {from: jobs}, http: {}}":       true,
		"{http: {}, queue: {from: jobs}}":       false,
		"{<<: {queue: {from: jobs}}, http: {}}": false,
	} {
		f := fileOf(t, "{entries: {api: {triggers: ["+item+"]}}, resources: {jobs: {type: queue}}}")
		if got := len(f.uses().bound["api"]) == 1; got != bound {
			t.Errorf("%s: bound is %v", item, got)
		}
	}
}

// A key that was not read is spoken of by the finding of the item alone, whatever another
// row says of such a key, and the trigger that acted stays.
func TestKeyThatWasNotRead(t *testing.T) {
	const cron = "cron: {schedule: '* * * * *', path: /t}"
	for _, c := range []struct {
		items  string
		others []string // what is found in the triggers beside the finding of the first item
		left   string
	}{
		{"{http: {port: 80}, stream: {from: ev}}", nil, `[{"http":{"port":80}}]`},
		{"{" + cron + ", queue: {from: ev}}", nil, `[{"cron":{"path":"/t","schedule":"* * * * *"}}]`},
		{"{queue: {from: jobs}, stream: {from: ev}}", nil, `[{"queue":{"from":"jobs"}}]`},
		{"{http: {}, queue: {from: db}}", nil, `[{"http":{}}]`},
		{"{http: {}, queue: {from: more}}", nil, `[{"http":{}}]`},
		{"{http: {}, cron: {schedule: '* * * * *'}}", nil, `[{"http":{}}]`},
		{"{" + cron + ", http: {path: /x, public: true, tls: 1}}", nil, `[{"cron":{"path":"/t","schedule":"* * * * *"}}]`},
		{"{" + cron + ", http: {port: 1}}, {http: {port: 2}}", nil, `[{"cron":{"path":"/t","schedule":"* * * * *"}},{"http":{"port":2}}]`},
		{"{queue: {from: jobs}, http: {port: 1}}, {queue: {from: jobs}}", []string{"queue-repeated"}, `[{"queue":{"from":"jobs"}}]`},
		{"{http: {path: /x}, queue: {from: jobs}}", []string{"http-path"}, `[{"http":{}}]`},
		{"{stream: {from: ev}, http: {}}", []string{"trigger-stream"}, `[{"stream":{"from":"ev"}}]`},
		{"{<<: {stream: {from: ev}}, http: {path: /x}}", nil, ""},
		{"{<<: {queue: {from: ev}}, http: {path: /x}}", nil, ""},
	} {
		s := checked(t, "{entries: {api: {uses: [jobs], triggers: ["+c.items+"]}}, resources: {ev: {type: stream}, jobs: {type: queue}, more: {type: queue}, db: {type: cache}}}")
		var others []string
		for i, f := range s.found {
			switch {
			case f.row.id == "trigger-keys":
				if hint := s.told[i].hint(); strings.Contains(hint, `"stream" act`) || len(s.told[i].offers) > 1 {
					t.Errorf("%s: %s", c.items, hint)
				}
			case strings.HasPrefix(f.exact(), "/entries/api/triggers"):
				others = append(others, f.row.id)
			}
		}
		if !slices.Equal(others, c.others) {
			t.Errorf("%s: %q is found as well, want %q", c.items, others, c.others)
		}
		after, _ := s.atOnce(t, 0)
		if left := textOfTree(t, mapOf(mapOf(mapOf(after.tree)["entries"])["api"])["triggers"]); c.left != "" && left != c.left {
			t.Errorf("%s: %s is left", c.items, left)
		} else if c.left == "" && len(listOf(mapOf(mapOf(mapOf(after.tree)["entries"])["api"])["triggers"])) != 1 {
			t.Errorf("%s: the trigger is gone", c.items)
		}
	}
}

// A "settings" that states no names gives a detail no other name.
func TestSettingsOfNothing(t *testing.T) {
	for settings, offers := range map[string]int{"": 1, "{}": 1, "{url: OTHER}": 0, "{url: }": 0, "[]": 0, "x": 0} {
		s := checked(t, "{entries: {api: {uses: [a]}}, resources: {a: {type: cache, settings: "+settings+"}, b: {type: cache}}}")
		never := []string{"other names"}
		if strings.HasPrefix(settings, "{url") {
			never = nil
		}
		wants(t, told(t, s, "shared-type-name default-changed /resources/a"), settings, offers, nil, never)
		if offers > 0 {
			after, _ := s.atOnce(t, 0)
			if got := textOfTree(t, mapOf(mapOf(mapOf(after.tree)["resources"])["a"])["settings"]); got != `{"url":"REDIS_URL"}` {
				t.Errorf("%q: %s", settings, got)
			}
		}
	}
}

// TestManyMentions: to remove a resource that very many things name is one offer with an
// edit for each. The steps grow as the edits do, and each part it writes is asked about
// once.
func TestManyMentions(t *testing.T) {
	steps := func(n int) int {
		var b strings.Builder
		b.WriteString("resources: {events: {type: stream}}\nentries:\n  api:\n    uses:\n")
		for range n {
			b.WriteString("      - events\n")
		}
		r := read(t, b.String())
		w := newWork(maxWork)
		f := newFile("f", r.Tree, r.Places, w)
		asked, plain := 0, f.plain
		f.plain = func(pointer string, onKey bool) bool { asked++; return plain(pointer, onKey) }
		found := unversioned(f)
		if w.out || len(found) != 2 || !strings.HasPrefix(found[1].Hint, "remove the resource") {
			t.Fatalf("%d mentions: %+v", n, found)
		}
		if asked < n || asked > n+10 {
			t.Errorf("%d mentions: %d parts are asked about", n, asked)
		}
		return maxWork - w.left
	}
	few, many := steps(10_000), steps(90_000)
	t.Logf("%d and %d steps", few, many)
	if many > 10*few || many < 2*90_000 {
		t.Error(fmt.Sprintf("%d steps for nine times the edits of %d", many, few))
	}
}

// Two triggers that name what is no queue do not repeat each other: each of them asks for a
// queue, and the two may get two.
func TestTriggersForNoQueue(t *testing.T) {
	const text = "{entries: {api: {triggers: [{queue: {from: ID}}, {queue: {from: ID}}]}}, resources: {db: {type: cache}, jobs: {type: queue}}}"
	for id, want := range map[string]bool{"jobs": true, "db": false, "gone": false} {
		s := checked(t, strings.ReplaceAll(text, "ID", id))
		if got := strings.Contains(strings.Join(labels(s.found), "\n"), "queue-repeated"); got != want {
			t.Errorf("%s: a repeated trigger is reported: %v", id, got)
		}
	}
}
