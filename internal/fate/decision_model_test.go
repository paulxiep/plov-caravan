package fate

import (
	"cmp"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// What becomes of the "path" of a secret from the environment is worked out here by brute
// force over the tree. The policy: "path" is to become "name", and each entry that uses the
// secret then gets the setting that "path" states. That is decided on the file as it is, with
// everything that gives a name now still in its place.
//
// Nothing of the code under test is asked. Who gives an entry which name now is counted by
// originsOf. The files are of one family: entries with "uses", and secrets from the environment
// with an id, a "name" and a "path". Something else than a secret can give a name, and keeps it.

// modelStanding is what a proposal comes to, the weakest first.
type modelStanding uint8

const (
	modelSafe      modelStanding = iota // nothing gives an entry the name, and no other proposal would
	modelContested                      // nothing gives it now, and another proposal would as well
	modelTogether                       // something gives it now, and is to give it up by a proposal of its own
	modelFixed                          // something gives it now and keeps it
)

func (s modelStanding) String() string {
	return []string{"safe", "contested", "together", "fixed owner"}[s]
}

// modelEnding says of a proposal that waits for others whether it is enough to change them together.
type modelEnding uint8

const (
	modelEndsNowhere   modelEnding = iota // the proposal waits for nothing
	modelEndsEnough                       // each name that is needed gets free
	modelEndsInRing                       // the same, and the proposal is one that another of them waits for
	modelEndsContested                    // two of those that change together would take one name
	modelEndsBlocked                      // something keeps a name that one of them needs
)

func (e modelEnding) String() string {
	return []string{"no end", "enough", "a ring", "a name that two would take", "blocked"}[e]
}

// modelConflict is one name of one entry that a proposal would give it, with what else gives or
// would give it.
type modelConflict struct {
	entry, setting, taker string
	owners                []origin
}

// modelled is what the policy says of one proposal. The conflict that decides is the first one
// by entry, setting and taker: of a fixed owner its own, of a blocked end the last one of the
// chain.
type modelled struct {
	standing       modelStanding
	end            modelEnding
	entry, setting string
	taker          string
	owner          origin
	deciding       []modelConflict // all that decide alike, the first of them first
	group          []string        // the secrets that are to be changed together, sorted
	// beside is the first name that one of the group gives an entry, and that a proposal outside of
	// the group asks for as well. That one is the taker, and the first of the group its owner.
	beside *modelConflict
}

func (e modelled) String() string {
	return fmt.Sprintf("%v, %v, entry %q, setting %q, taker %q, owner %v", e.standing, e.end, e.entry, e.setting, e.taker, e.owner)
}

// modelOf is the family of files as the policy sees it.
type modelOf struct {
	now    map[string]map[string][]origin // by the entry and the setting
	wants  map[string]string              // the name that each proposal would give, by the secret
	usedBy map[string][]string            // the entries that use a secret, sorted
}

func secretOrigin(id string) origin { return origin{"secrets", id, ""} }

func newModel(t testing.TB, tree any) modelOf {
	t.Helper()
	m := modelOf{now: originsOf(t, tree), wants: map[string]string{}, usedBy: map[string][]string{}}
	root := mapOf(tree)
	for id, s := range mapOf(root["secrets"]) {
		secret := mapOf(s)
		if from, states := secret["from"]; states && from != "env" {
			t.Fatalf("the secret %q is not of the family: from %v", id, from)
		}
		if to := textOf(secret["path"]); to != "" && to != naming.Secret(id, textOf(secret["name"])) {
			m.wants[id] = to
		}
	}
	for _, entry := range sortedKeys(mapOf(root["entries"])) {
		for _, item := range listOf(mapOf(mapOf(root["entries"])[entry])["uses"]) {
			if id := textOf(item); !slices.Contains(m.usedBy[id], entry) {
				m.usedBy[id] = append(m.usedBy[id], entry)
			}
		}
	}
	return m
}

// leaves says whether what gives a name now is to get another one.
func (m modelOf) leaves(o origin) bool { return o.section == "secrets" && m.wants[o.id] != "" }

// meets returns what a proposal meets in one entry: what gives the name now and keeps it, what
// gives it now and leaves it, and the other proposals for it.
func (m modelOf) meets(id, entry string) (keeps, leaves, asks []origin) {
	to := m.wants[id]
	for _, o := range m.now[entry][to] {
		if m.leaves(o) {
			leaves = append(leaves, o)
		} else {
			keeps = append(keeps, o)
		}
	}
	for _, other := range sortedKeys(m.wants) {
		if other != id && m.wants[other] == to && slices.Contains(m.usedBy[other], entry) {
			asks = append(asks, secretOrigin(other))
		}
	}
	return keeps, leaves, asks
}

// decide works out one proposal. The group of one that waits for others is itself, what is to
// leave the names that it gets, and so on. Where something keeps such a name in an entry, nothing
// that is to leave it there is of the group, since that would not free the name. The end is what the changes of the group alone come
// to: two of the group that take one name are an end, and a proposal from outside is none,
// whether the name is free now or something is to leave it. That one is beside the group.
func (m modelOf) decide(id string) modelled {
	var fixed, contested []modelConflict
	waits := false
	for _, entry := range m.usedBy[id] {
		keeps, leaves, asks := m.meets(id, entry)
		c := modelConflict{entry: entry, setting: m.wants[id], taker: id}
		switch {
		case len(keeps) > 0:
			c.owners, fixed = keeps, append(fixed, modelConflict{entry, m.wants[id], id, keeps})
		case len(leaves) > 0:
			waits = true
		case len(asks) > 0:
			contested = append(contested, modelConflict{entry, m.wants[id], id, asks})
		}
	}
	switch {
	case len(fixed) > 0:
		return m.decided(modelled{standing: modelFixed}, fixed)
	case !waits && len(contested) > 0:
		return m.decided(modelled{standing: modelContested}, contested)
	case !waits:
		return modelled{}
	}

	// All proposals that this one needs, and that those need.
	group, round := []string{id}, false
	for next := 0; next < len(group); next++ {
		for _, entry := range m.usedBy[group[next]] {
			keeps, leaves, _ := m.meets(group[next], entry)
			if len(keeps) > 0 {
				continue
			}
			for _, o := range leaves {
				round = round || o.id == id
				if !slices.Contains(group, o.id) {
					group = append(group, o.id)
				}
			}
		}
	}
	slices.Sort(group)
	e := modelled{standing: modelTogether, end: modelEndsEnough, group: group}
	if round {
		e.end = modelEndsInRing
	}
	var blocked, twice, beside []modelConflict
	for _, member := range group {
		for _, entry := range m.usedBy[member] {
			keeps, _, asks := m.meets(member, entry)
			c := modelConflict{entry: entry, setting: m.wants[member], taker: member}
			var inside []origin
			for _, o := range asks {
				if slices.Contains(group, o.id) {
					inside = append(inside, o)
				}
			}
			if len(keeps) > 0 {
				blocked = append(blocked, modelConflict{entry, c.setting, member, keeps})
			}
			if len(inside) > 0 && member < inside[0].id { // of several the first tells it
				twice = append(twice, modelConflict{entry, c.setting, member, inside})
			}
			if len(inside) > 0 && inside[0].id < member {
				continue // the first of the group tells it
			}
			for _, id := range sortedKeys(m.wants) {
				if o := secretOrigin(id); slices.Contains(asks, o) && !slices.Contains(inside, o) {
					beside = append(beside, modelConflict{entry, c.setting, id, []origin{secretOrigin(member)}})
					break
				}
			}
		}
	}
	if len(beside) > 0 {
		first := slices.MinFunc(beside, compareModelConflicts)
		e.beside = &first
	}
	switch {
	case len(blocked) > 0:
		e.end = modelEndsBlocked
		return m.decided(e, blocked)
	case len(twice) > 0:
		e.end = modelEndsContested
		return m.decided(e, twice)
	}
	return e
}

func compareModelConflicts(a, b modelConflict) int {
	return cmp.Or(cmp.Compare(a.entry, b.entry), cmp.Compare(a.setting, b.setting), cmp.Compare(a.taker, b.taker))
}

func (m modelOf) decided(e modelled, all []modelConflict) modelled {
	slices.SortFunc(all, compareModelConflicts)
	first := all[0]
	e.deciding, e.entry, e.setting, e.taker, e.owner = all, first.entry, first.setting, first.taker, first.owners[0]
	return e
}

// decideAll works out every proposal of a file, by the secret.
func decideAll(t testing.TB, tree any) map[string]modelled {
	t.Helper()
	m, out := newModel(t, tree), map[string]modelled{}
	for id := range m.wants {
		out[id] = m.decide(id)
	}
	return out
}

// pathsToNames are the edits by which some secrets get what "path" states as their name.
func pathsToNames(tree any, ids ...string) []edit.Edit {
	var out []edit.Edit
	for _, id := range ids {
		path := textOf(mapOf(mapOf(mapOf(tree)["secrets"])[id])["path"])
		out = append(out, remove("/secrets/"+id+"/path"), set("/secrets/"+id+"/name", path))
	}
	return out
}

// onceMade says which entries get a name from several origins after the proposals of some
// secrets, that they do not get so before.
func onceMade(t testing.TB, tree any, ids ...string) []string {
	t.Helper()
	after, fault := edit.Apply(tree, pathsToNames(tree, ids...)...)
	if fault != nil {
		t.Fatalf("the proposals of %q do not apply: %+v", ids, *fault)
	}
	return worsened(originsOf(t, tree), originsOf(t, after))
}

// decisionExample is a file in which four names of "start" are held, and the last of what holds
// them has nowhere to go.
const decisionExample = `name: s
entries:
  e1: {uses: [start, b1]}
  e2: {uses: [start, b2]}
  e3: {uses: [start, b3]}
  e4: {uses: [start, b4, fixed]}
secrets:
  start: {from: env, path: HELD}
  b1: {from: env, name: HELD, path: NEXT1}
  b2: {from: env, name: HELD, path: NEXT2}
  b3: {from: env, name: HELD, path: NEXT3}
  b4: {from: env, name: HELD, path: NEXT4}
  fixed: {from: env, name: NEXT4}
targets: {dev: {runtime: docker-compose, entries: {e1: container, e2: container, e3: container, e4: container}}}
`

// TestDecisionModel holds the enumeration against files that were worked out by hand.
func TestDecisionModel(t *testing.T) {
	type all = map[string]modelled
	said := func(s modelStanding, end modelEnding, entry, setting, taker, owner string) modelled {
		return modelled{standing: s, end: end, entry: entry, setting: setting, taker: taker, owner: secretOrigin(owner)}
	}
	asked := func(e modelled, entry, setting, taker, owner string) modelled {
		e.beside = &modelConflict{entry, setting, taker, []origin{secretOrigin(owner)}}
		return e
	}
	safe, enough, round := modelled{}, modelled{standing: modelTogether, end: modelEndsEnough}, modelled{standing: modelTogether, end: modelEndsInRing}
	for _, c := range []struct {
		name, text string
		want       all
	}{
		{"four that hold a name, and the last has nowhere to go", decisionExample, all{
			"start": said(modelTogether, modelEndsBlocked, "e4", "NEXT4", "b4", "fixed"),
			"b1":    safe, "b2": safe, "b3": safe,
			"b4": said(modelFixed, modelEndsNowhere, "e4", "NEXT4", "b4", "fixed"),
		}},
		{"the same with a free end", strings.Replace(decisionExample, "name: NEXT4", "name: FREE", 1),
			all{"start": enough, "b1": safe, "b2": safe, "b3": safe, "b4": safe}},
		{"a swap", "entries: {api: {uses: [a, b]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: A}}", all{"a": round, "b": round}},
		{"a ring and one that leads into it", "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: B}, b: {path: A}, c: {path: A}}",
			// "a" is to leave A for both b and c, and c waits for a, which waits for b, which would take A as c would.
			all{"a": asked(round, "api", "A", "c", "b"), "b": asked(round, "api", "A", "c", "b"), "c": said(modelTogether, modelEndsContested, "api", "A", "b", "c")}},
		{"a swap apart in two entries", "entries: {api: {uses: [a, b]}, web: {uses: [a]}}\nsecrets: {a: {path: B}, b: {path: A}}", all{"a": round, "b": round}},
		{"a name that something keeps, beside one that leaves it", "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X}}",
			all{"a": said(modelFixed, modelEndsNowhere, "api", "X", "a", "c"), "b": safe}},
		{"kept in one entry and left in another", "entries: {api: {uses: [a, b]}, web: {uses: [a, c]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X}}",
			all{"a": said(modelFixed, modelEndsNowhere, "web", "X", "a", "c"), "b": safe}},
		{"two that ask", "entries: {api: {uses: [a, b]}}\nsecrets: {a: {path: X}, b: {path: X}}",
			all{"a": said(modelContested, modelEndsNowhere, "api", "X", "a", "b"), "b": said(modelContested, modelEndsNowhere, "api", "X", "b", "a")}},
		{"two that ask in entries of their own", "entries: {api: {uses: [a]}, web: {uses: [b]}}\nsecrets: {a: {path: X}, b: {path: X}}", all{"a": safe, "b": safe}},
		{"a chain to a name that another one asks for", "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: B}, b: {path: X}, c: {path: X}}",
			all{"a": asked(enough, "api", "X", "c", "b"), "b": said(modelContested, modelEndsNowhere, "api", "X", "b", "c"), "c": said(modelContested, modelEndsNowhere, "api", "X", "c", "b")}},
		{"a chain to an entry of its own", "entries: {api: {uses: [a, b]}, web: {uses: [b, c]}}\nsecrets: {a: {path: B}, b: {path: C}, c: {}}",
			all{"a": said(modelTogether, modelEndsBlocked, "web", "C", "b", "c"), "b": said(modelFixed, modelEndsNowhere, "web", "C", "b", "c")}},
		{"two that wait for one", "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: X}, b: {path: X}, c: {name: X, path: Y}}",
			all{"a": asked(enough, "api", "X", "b", "a"), "b": asked(enough, "api", "X", "a", "b"), "c": safe}},
		{"a name that comes twice already", "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {name: X}, b: {name: X, path: Y}, c: {path: Z}}", all{"b": safe, "c": safe}},
		{"a path that says what is so already", "entries: {api: {uses: [a, b]}}\nsecrets: {a: {path: A}, b: {name: C, path: C}}", all{}},
		{"a resource that has the name", "entries: {api: {uses: [a, c]}}\nresources: {c: {type: cache}}\nsecrets: {a: {path: REDIS_URL}}",
			all{"a": {standing: modelFixed, entry: "api", setting: "REDIS_URL", taker: "a", owner: origin{"resources", "c", "url"}}}},
	} {
		got := decideAll(t, read(t, c.text).Tree)
		if len(got) != len(c.want) {
			t.Errorf("%s: proposals of %q, want %q", c.name, sortedKeys(got), sortedKeys(c.want))
		}
		for id, want := range c.want {
			g := got[id]
			g.deciding, g.group = nil, nil
			if !reflect.DeepEqual(g, want) {
				t.Errorf("%s: %q is %v, beside it %v, want %v and %v", c.name, id, g, g.beside, want, want.beside)
			}
		}
	}
}

// familyFile makes a file of the family. The ids give the names A to F where nothing else is
// stated, so that a name can be one that nobody wrote.
func familyFile(r *rand.Rand) string {
	pool := []string{"A", "B", "C", "D", "HELD", "NEXT", "THIRD", "LAST"}
	pool = pool[r.Intn(3) : 5+r.Intn(4)]
	ids := []string{"a", "b", "c", "d", "e", "f"}[:2+r.Intn(5)]
	entries, placed := []string{"api", "cron", "job", "mail", "web"}[:1+r.Intn(5)], []string{}
	var b strings.Builder
	b.WriteString("name: s\nentries:\n")
	for _, entry := range entries {
		var uses []string
		for _, id := range ids {
			if r.Intn(5) > 1 {
				uses = append(uses, id)
			}
		}
		fmt.Fprintf(&b, "  %s: {uses: [%s]}\n", entry, strings.Join(uses, ", "))
		placed = append(placed, entry+": container")
	}
	b.WriteString("secrets:\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "  %s: {from: env", id)
		if r.Intn(2) == 0 {
			fmt.Fprintf(&b, ", name: %s", pool[r.Intn(len(pool))])
		}
		if r.Intn(4) > 0 {
			fmt.Fprintf(&b, ", path: %s", pool[r.Intn(len(pool))])
		}
		b.WriteString("}\n")
	}
	fmt.Fprintf(&b, "targets: {dev: {runtime: docker-compose, entries: {%s}}}\n", strings.Join(placed, ", "))
	return b.String()
}

// TestDecisionModelAgreesWithTheFile makes the changes that the enumeration judges, and counts
// again who gives what. It asks nothing of the code under test.
func TestDecisionModelAgreesWithTheFile(t *testing.T) {
	r := rand.New(rand.NewSource(71))
	var w wrongs
	kinds, beside := map[string]int{}, 0
	for range filesOfDecisions {
		text := familyFile(r)
		tree := read(t, text).Tree
		all := decideAll(t, tree)
		var safe []string
		for _, id := range sortedKeys(all) {
			e := all[id]
			kinds[e.standing.String()+", "+e.end.String()]++
			alone := onceMade(t, tree, id)
			switch e.standing {
			case modelSafe:
				safe = append(safe, id)
				if len(alone) > 0 {
					w.add(text, "a safe name comes twice")
				}
			case modelTogether, modelFixed:
				if len(alone) == 0 && len(originsOf(t, tree)[e.entry][e.setting]) < 2 && e.standing == modelFixed {
					w.add(text, "a name with an owner does not come twice")
				}
			case modelContested:
				if len(alone) > 0 || len(onceMade(t, tree, id, e.owner.id)) == 0 {
					w.add(text, "a contested name comes twice alone, or not with the other one")
				}
			}
			if e.standing != modelTogether {
				continue
			}
			made := onceMade(t, tree, e.group...)
			after, fault := edit.Apply(tree, pathsToNames(tree, e.group...)...)
			if fault != nil {
				t.Fatalf("%+v", *fault)
			}
			count := originsOf(t, after)
			if b := e.beside; b != nil {
				beside++
				if got := count[b.entry][b.setting]; !slices.Contains(got, b.owners[0]) || slices.Contains(got, secretOrigin(b.taker)) {
					w.add(text, "a name that one of the group gives and another asks for does not come from the one alone")
				}
				if len(onceMade(t, tree, append([]string{b.taker}, e.group...)...)) == 0 && len(severalOf(originsOf(t, tree))) == 0 {
					w.add(text, "with the one beside the group no name comes twice")
				}
			}
			switch e.end {
			case modelEndsEnough, modelEndsInRing:
				if len(made) > 0 {
					w.add(text, "changed together a name comes twice, and they are enough")
				}
			case modelEndsBlocked:
				// A name that comes twice before is not made to come twice.
				if len(originsOf(t, tree)[e.entry][e.setting]) < 2 && !slices.ContainsFunc(made, func(line string) bool { return strings.HasPrefix(line, e.entry+" gets "+e.setting+" ") }) {
					w.add(text, "a name that something keeps does not come twice there")
				}
			case modelEndsContested:
				if got := count[e.entry][e.setting]; !slices.Contains(got, secretOrigin(e.taker)) || !slices.Contains(got, e.owner) {
					w.add(text, "two of those that are changed together take one name, and it does not come twice")
				}
			}
		}
		if len(onceMade(t, tree, safe...)) > 0 {
			w.add(text, "all safe names together come twice")
		}
	}
	t.Logf("%v; in %d another proposal asks for a name of those that change together", kinds, beside)
	for _, kind := range []string{"safe, no end", "contested, no end", "fixed owner, no end", "together, enough", "together, a ring", "together, a name that two would take", "together, blocked"} {
		if kinds[kind] < filesOfDecisions/100 {
			t.Errorf("%d are %s, which is too few to show anything", kinds[kind], kind)
		}
	}
	w.report(t)
}
