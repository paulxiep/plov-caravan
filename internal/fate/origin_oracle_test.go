package fate

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/naming"
)

// Which setting names an entry gets, and what gives them, is counted here from the tree and
// the table of names alone. Nothing of the code under test is asked, so that a mistake there
// is not repeated here.

// origin is what gives an entry a setting name. The section is "resources", "secrets", or
// "selector" with no id and the type as the detail. Two details of one resource are two
// origins.
type origin struct{ section, id, detail string }

// originsOf returns, for each entry, each setting name that it gets and the origins that give
// it, sorted. A name that cannot be read gives none. A detail that only some engines have is
// taken to be there, whatever provides the resource.
func originsOf(t testing.TB, tree any) map[string]map[string][]origin {
	t.Helper()
	root := mapOf(tree)
	if root == nil {
		t.Fatalf("the tree is a %T", tree)
	}
	resources, secrets := mapOf(root["resources"]), mapOf(root["secrets"])
	ofType := map[string]int{}
	for _, r := range resources {
		ofType[textOf(mapOf(r)["type"])]++
	}
	out := map[string]map[string][]origin{}
	for entry, e := range mapOf(root["entries"]) {
		ids := map[string]bool{}
		for _, item := range listOf(mapOf(e)["uses"]) {
			id := textOf(item)
			if m := mapOf(item); m != nil {
				id = textOf(m["resource"])
			}
			ids[id] = true
		}
		for _, item := range listOf(mapOf(e)["triggers"]) {
			id := textOf(mapOf(mapOf(item)["queue"])["from"])
			if textOf(mapOf(resources[id])["type"]) == "queue" {
				ids[id] = true
			}
		}
		got := map[string][]origin{}
		give := func(setting string, from origin) {
			if setting != "" && !slices.Contains(got[setting], from) {
				got[setting] = append(got[setting], from)
			}
		}
		for id := range ids {
			if r, there := resources[id]; there {
				kind := textOf(mapOf(r)["type"])
				if !naming.Known(kind) {
					continue
				}
				give(naming.Selector(kind), origin{"selector", "", kind})
				settings := mapOf(r)["settings"]
				if settings != nil && mapOf(settings) == nil {
					continue
				}
				stated := map[string]string{}
				for detail, name := range mapOf(settings) {
					stated[detail] = textOf(name)
				}
				for _, n := range (naming.Resource{ID: id, Type: kind, Sole: ofType[kind] == 1, Stated: stated}).Names() {
					give(n.Setting, origin{"resources", id, n.Detail})
				}
			} else if s, there := secrets[id]; there {
				if name, states := mapOf(s)["name"]; !states || textOf(name) != "" {
					give(naming.Secret(id, textOf(name)), origin{"secrets", id, ""})
				}
			}
		}
		for _, from := range got {
			slices.SortFunc(from, func(a, b origin) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		}
		out[entry] = got
	}
	return out
}

// severalOf keeps the names that more than one origin gives. A target has one region, so the
// buckets that give it under one name are one origin there.
func severalOf(all map[string]map[string][]origin) map[string]map[string][]origin {
	out := map[string]map[string][]origin{}
	for entry, names := range all {
		for setting, from := range names {
			if countOf(from) > 1 {
				if out[entry] == nil {
					out[entry] = map[string][]origin{}
				}
				out[entry][setting] = from
			}
		}
	}
	return out
}

// countOf counts the origins of a name, with one for all that give the region.
func countOf(from []origin) int {
	count, region := 0, 0
	for _, o := range from {
		if o.section == "resources" && o.detail == "region" {
			region = 1
		} else {
			count++
		}
	}
	return count + region
}

// worsened says of which names an entry has more origins than before, where it has several
// now and had not several before.
func worsened(before, after map[string]map[string][]origin) []string {
	var out []string
	for entry, names := range severalOf(after) {
		for setting, from := range names {
			if countOf(before[entry][setting]) < 2 {
				out = append(out, fmt.Sprintf("%s gets %s from %v", entry, setting, from))
			}
		}
	}
	slices.Sort(out)
	return out
}

// thingsOf returns origins as a hint names them, without the detail of a resource.
func thingsOf(from []origin) []string {
	var out []string
	for _, o := range from {
		if o.section == "selector" {
			out = append(out, "selector "+o.detail)
		} else {
			out = append(out, o.section+" "+o.id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// The words that a hint about names is made of.
const (
	besidesThat  = ", and besides that "
	forEachName  = ": for each of these names, one of them has to state another name"
	moreNames    = ", and more names come twice in the same way"
	compareNames = "check the definition again before the version is stated"
	isFact       = "one of them has to state another name"
	getsOne      = " would get one setting name "
)

// saidGroup is one part of a sentence about names: which entries get one name, and from what.
type saidGroup struct {
	words   string
	entries []string // none where the ids are withheld
	things  []string // what gives or would give the name, in order
	owners  []string // in a proposal, those of which the hint says that they give it already
	fact    bool     // the file is so, and it is no proposal
}

var (
	endOfNames  = regexp.MustCompile(`one of them has to state another name|decide which of (them|these bindings)|each needs a name of its own`)
	entriesSaid = regexp.MustCompile(`(?:the entry|the entries|some entries|an entry)((?:(?:, | and | )"[^"]*")*)$`)
	inQuotes    = regexp.MustCompile(`"([^"]*)"`)
	thingSaid   = regexp.MustCompile(`the (resource|secret) "([^"]*)"|what engine "([^"]*)" has`)
)

func thingsSaid(words string) []string {
	var out []string
	for _, m := range thingSaid.FindAllStringSubmatch(words, -1) {
		if m[1] != "" {
			out = append(out, m[1]+"s "+m[2])
		} else {
			out = append(out, "selector "+m[3])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// groupsIn reads the parts of each sentence about names of a hint, each by itself.
func groupsIn(hint string) []saidGroup {
	var out []saidGroup
	for rest := hint; strings.Contains(rest, getsOne); {
		start := strings.Index(rest, getsOne)
		end := endOfNames.FindStringIndex(rest[start:])
		if end == nil {
			end = []int{len(rest) - start, len(rest) - start} // words with an end of their own are no fact
		}
		sentence, last := rest[:start+end[0]], rest[start+end[0]:start+end[1]]
		for _, part := range strings.Split(sentence, besidesThat) {
			before, after, ok := strings.Cut(part, getsOne)
			said := entriesSaid.FindStringSubmatch(before)
			if !ok || said == nil { // it is not complete in itself, and names no entry
				out = append(out, saidGroup{words: part, fact: last == isFact})
				continue
			}
			after, _, _ = strings.Cut(after, ", and an entry can have a name from one source only")
			g := saidGroup{words: part, fact: last == isFact}
			for _, m := range inQuotes.FindAllStringSubmatch(said[1], -1) {
				g.entries = append(g.entries, m[1])
			}
			if at := strings.Index(after, "already get"); at >= 0 {
				g.owners = thingsSaid(after[at:])
			}
			g.things = thingsSaid(after)
			out = append(out, g)
		}
		rest = rest[start+end[1]:]
	}
	return out
}

func TestOriginsOfAnEntry(t *testing.T) {
	type names = map[string][]origin
	db := func(id, detail string) origin { return origin{"resources", id, detail} }
	for _, c := range []struct {
		name, text string
		want       names // of the entry "api", those that are looked at
		absent     []string
		count      int // of all its names
	}{
		{"two details under one name", "entries: {api: {uses: [db]}}\nresources: {db: {type: db.sql, settings: {host: SAME, url: SAME}}}",
			names{"SAME": {db("db", "host"), db("db", "url")}, "DATABASE_PORT": {db("db", "port")}}, []string{"DATABASE_URL", "DATABASE_HOST"}, 5},
		{"a stated name that is the plain one of another detail", "entries: {api: {uses: [db]}}\nresources: {db: {type: db.sql, settings: {host: DATABASE_URL}}}",
			names{"DATABASE_URL": {db("db", "host"), db("db", "url")}}, []string{"DATABASE_HOST"}, 5},
		{"a queue by two routes", "entries: {api: {uses: [jobs], triggers: [{queue: {from: jobs}}, {queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}",
			names{"QUEUE_URL": {db("jobs", "url")}, "CARAVAN_QUEUE_BACKEND": {{"selector", "", "queue"}}}, nil, 2},
		{"a queue by a trigger alone", "entries: {api: {triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}",
			names{"QUEUE_URL": {db("jobs", "url")}}, nil, 2},
		{"a trigger that names no queue", "entries: {api: {triggers: [{queue: {from: c}}, {queue: {from: nothing}}]}}\nresources: {c: {type: cache}}", names{}, nil, 0},
		{"one database", "entries: {api: {uses: [a]}}\nresources: {a: {type: db.sql}}", names{"DATABASE_URL": {db("a", "url")}}, []string{"A_URL"}, 6},
		{"two databases, one of them not used", "entries: {api: {uses: [a]}}\nresources: {a: {type: db.sql}, b-two: {type: db.sql}}", names{"A_URL": {db("a", "url")}}, []string{"DATABASE_URL", "B_TWO_URL"}, 6},
		{"two databases", "entries: {api: {uses: [a, b-two]}}\nresources: {a: {type: db.sql}, b-two: {type: db.sql}}", names{"A_URL": {db("a", "url")}, "B_TWO_URL": {db("b-two", "url")}}, []string{"DATABASE_URL"}, 12},
		{"two queues, one selector", "entries: {api: {uses: [one], triggers: [{queue: {from: two}}]}}\nresources: {one: {type: queue}, two: {type: queue}}",
			names{"CARAVAN_QUEUE_BACKEND": {{"selector", "", "queue"}}, "ONE_URL": {db("one", "url")}, "TWO_URL": {db("two", "url")}}, nil, 3},
		{"a secret under the name of a selector", "entries: {api: {uses: [one, key]}}\nresources: {one: {type: queue}}\nsecrets: {key: {name: CARAVAN_QUEUE_BACKEND}}",
			names{"CARAVAN_QUEUE_BACKEND": {{"secrets", "key", ""}, {"selector", "", "queue"}}}, nil, 2},
		{"secrets with and without a name", "entries: {api: {uses: [api-key, other]}}\nsecrets: {api-key: {from: env}, other: {from: env, name: STATED}}",
			names{"API_KEY": {{"secrets", "api-key", ""}}, "STATED": {{"secrets", "other", ""}}}, []string{"OTHER"}, 2},
		{"names that cannot be read", "entries: {api: {uses: [a, b, c, k]}}\nresources: {a: {type: cache, settings: []}, b: {type: kv, settings: {url: ''}}, c: {type: llm}}\nsecrets: {k: {name: 5}}", names{}, nil, 0},
	} {
		got := originsOf(t, fileOf(t, c.text).tree)["api"]
		for setting, want := range c.want {
			if !reflect.DeepEqual(got[setting], want) {
				t.Errorf("%s: %s comes from %v, want %v", c.name, setting, got[setting], want)
			}
		}
		for _, setting := range c.absent {
			if from, there := got[setting]; there {
				t.Errorf("%s: %s comes from %v, want nothing", c.name, setting, from)
			}
		}
		if len(got) != c.count {
			t.Errorf("%s: %d names, want %d: %v", c.name, len(got), c.count, got)
		}
	}
	before := map[string]map[string][]origin{"api": {"A": {{"secrets", "x", ""}}, "B": {{"secrets", "x", ""}, {"secrets", "y", ""}}}}
	after := map[string]map[string][]origin{"api": {"A": {{"secrets", "x", ""}, {"secrets", "y", ""}}, "B": {{"secrets", "x", ""}, {"secrets", "z", ""}}}}
	if got := worsened(before, after); len(got) != 1 || !strings.Contains(got[0], "gets A ") {
		t.Errorf("worse are %q", got)
	}
}

// The reader of the sentences is held against sentences written by hand.
func TestOriginGroupsAreRead(t *testing.T) {
	const hint = `now the entry "api" would get one setting name from the secret "one" and from the details "host" and "url" of the resource "db"` + besidesThat +
		`the entries "api", "job" and "web" would get one setting name from Caravan, which says there what engine "queue" has and from the secret "key"` + forEachName + `; "runtime" is "aws"`
	got := groupsIn(hint)
	if len(got) != 2 || !got[0].fact || !slices.Equal(got[0].entries, []string{"api"}) || !slices.Equal(got[0].things, []string{"resources db", "secrets one"}) ||
		!slices.Equal(got[1].entries, []string{"api", "job", "web"}) || !slices.Equal(got[1].things, []string{"secrets key", "selector queue"}) {
		t.Errorf("read as %+v", got)
	}
	got = groupsIn(`the entry "api" would get one setting name from the secret "one", and it already gets that name from the resource "db", and an entry can have a name from one source only: decide which of these bindings changes`)
	if len(got) != 1 || got[0].fact || !slices.Equal(got[0].owners, []string{"resources db"}) {
		t.Errorf("read as %+v", got)
	}
}
