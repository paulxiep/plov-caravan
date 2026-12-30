package fate

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// What is decided of a setting name is held here against the enumeration as data, before any
// sentence is made of it, and then what the sentences do to it.

// limitsLookedAt are how much a hint may tell. What decides does not depend on them.
var limitsLookedAt = []limits{{1, 1}, shown, {8, 20}, {1000, 1000}}

// heldNames compares the verdicts of files with the enumeration.
type heldNames struct {
	decided, whole, told, hidden wrongs
	files, secrets, conflicts    int
	most                         int            // conflicts of one proposal
	kinds, ends                  map[string]int // the verdicts by what the enumeration says, and by what is compared
	renderings                   int
}

func newHeldNames() *heldNames {
	return &heldNames{kinds: map[string]int{}, ends: map[string]int{}}
}

func (h *heldNames) report(t *testing.T) {
	t.Helper()
	t.Logf("%d files, %d proposals %v", h.files, h.secrets, h.kinds)
	t.Logf("compared: %v", h.ends)
	t.Logf("%d conflicts, at most %d of one proposal", h.conflicts, h.most)
	t.Logf("%d renderings", h.renderings)
	t.Run("the verdict", h.decided.report)
	t.Run("all conflicts", h.whole.report)
	t.Run("told within every limit", h.told.report)
	t.Run("told within every limit, the ids withheld", h.hidden.report)
}

// namesHeld returns the reason of a verdict that is about names, and how many there are.
func namesHeld(v verdict) (*nameVerdict, int) {
	var found *nameVerdict
	n := 0
	for _, r := range v.reasons {
		if r.kind == nameHeld {
			found, n = r.names, n+1
		}
	}
	return found, n
}

func asOrigins(sources []source) []origin {
	var out []origin
	for _, s := range sources {
		out = append(out, origin(s))
	}
	return out
}

func originsInOrder(all []origin) []origin {
	return slices.SortedFunc(slices.Values(all), func(a, b origin) int {
		return cmp.Or(cmp.Compare(a.section, b.section), cmp.Compare(a.id, b.id), cmp.Compare(a.detail, b.detail))
	})
}

// foundConflict is a conflict with nothing of the code under test in it but the standing.
type foundConflict struct {
	entry, setting, taker string
	as                    standing
	others                string // that have the name or would take it, without the taker
}

func othersOf(all []origin, taker string) string {
	return fmt.Sprint(slices.DeleteFunc(originsInOrder(all), func(o origin) bool { return o == secretOrigin(taker) }))
}

// conflictsOf are all that the enumeration finds against a proposal, in order.
func (m modelOf) conflictsOf(id string) []foundConflict {
	var out []foundConflict
	for _, entry := range m.usedBy[id] {
		keeps, leaves, asks := m.meets(id, entry)
		c := foundConflict{entry: entry, setting: m.wants[id], taker: id}
		switch {
		case len(keeps) > 0:
			c.as, c.others = hasFixedOwner, othersOf(keeps, id)
		case len(leaves) > 0:
			c.as, c.others = needsTogether, othersOf(leaves, id)
		case len(asks) > 0:
			c.as, c.others = isContested, othersOf(asks, id)
		default:
			continue
		}
		out = append(out, c)
	}
	return out
}

var standingOfModel = map[modelStanding]standing{modelContested: isContested, modelTogether: needsTogether, modelFixed: hasFixedOwner}

var endingOfModel = map[modelEnding]ending{modelEndsContested: endsContested, modelEndsBlocked: endsBlocked}

// endOf is the end that a proposal is to have. An end is what can be reached: where it is enough
// to change all together, it is a ring where the proposal is in one or leads into one.
func (m modelOf) endOf(id string, e modelled) ending {
	if e.end != modelEndsEnough && e.end != modelEndsInRing {
		return endingOfModel[e.end]
	}
	for _, member := range append([]string{id}, m.waitsFor(id)...) {
		if slices.Contains(m.waitsFor(member), member) {
			return endsInRing
		}
	}
	return endsFree
}

// waitsFor are the proposals that one waits for, and those that they wait for in turn. The one
// itself is among them where they lead back to it.
func (m modelOf) waitsFor(id string) []string {
	var out []string
	for next := -1; next < len(out); next++ {
		from := id
		if next >= 0 {
			from = out[next]
		}
		for _, entry := range m.usedBy[from] {
			keeps, leaves, _ := m.meets(from, entry)
			if len(keeps) > 0 {
				continue
			}
			for _, o := range leaves {
				if !slices.Contains(out, o.id) {
					out = append(out, o.id)
				}
			}
		}
	}
	return out
}

// isFirst says whether a conflict is the first of those that decide by the enumeration. Of two that
// take one name the other one is the first after the taker, and of several that keep one any will do.
func isFirst(c conflict, all []modelConflict, kept bool) bool {
	first := all[0]
	if first.entry != c.entry || first.setting != c.setting || secretOrigin(first.taker) != origin(c.taker) {
		return false
	}
	return origin(c.owner()) == first.owners[0] || kept && slices.Contains(first.owners, origin(c.owner()))
}

// look compares every proposal of a file, and tells each with every limit.
func (h *heldNames) look(t *testing.T, name, text string) {
	t.Helper()
	s, alike := checked(t, text), checked(t, text)
	m, all := newModel(t, s.tree), decideAll(t, s.tree)
	where := "# " + name + "\n" + text
	h.files++
	withheld := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, plainly)
	judged := 0
	for i, f := range s.found {
		if f.row.id != "secret-path-environment" {
			continue
		}
		id := f.names[0]
		e, there := all[id]
		if !there {
			if _, n := namesHeld(s.told[i].verdict); n > 0 {
				h.decided.add(where, "a path that says the name there is has something against it")
			}
			continue
		}
		judged++
		h.compare(where, s.told[i], id, m, e, s.tree)
		v, _ := namesHeld(s.told[i].verdict)
		beside := v != nil && v.chain != nil && besideOf(v.chain) != nil

		// The hints of a file that states its version withhold the ids.
		pointer := "/secrets/" + id + "/path"
		withheld.Hint(pointer, true)
		of, answered := counselOfHint(withheld, f.row, pointer)
		if !answered {
			h.hidden.add(where, "the file with a version has no verdict")
			continue
		}
		if !sameVerdict(of.verdict, s.told[i].verdict) {
			h.hidden.add(where, "the file with a version has another verdict")
		}
		for _, l := range limitsLookedAt {
			for _, one := range []struct {
				c      counsel
				hidden bool
				into   *wrongs
			}{{s.told[i], false, &h.told}, {of, true, &h.hidden}} {
				h.renderings++
				steps := one.c.f.work.left
				hint := one.c.f.say(one.c.hit, one.c.verdict, l)
				if one.c.f.work.left != steps || one.c.f.work.out {
					one.into.add(where, "%v: to tell a finding takes %d steps", l, steps-one.c.f.work.left)
				}
				if !reflect.DeepEqual(one.c.verdict, alike.told[i].verdict) {
					one.into.add(where, "%v: to tell a finding changes what was decided", l)
				}
				if !one.hidden && (e.standing == modelFixed || e.standing == modelContested) && !entryNamed(hint, e.entry, false) {
					one.into.add(where, "%v: %v: the entry that decides is not named", l, e.standing)
				}
				if told := besideStarts.MatchString(hint); told != beside {
					one.into.add(where, "%v: %v, %v: a proposal beside the group is told: %t, and it is decided: %t", l, e.standing, e.end, told, beside)
				}
				for _, wrong := range toldWrong(hint, e, one.hidden) {
					one.into.add(where, "%v: %v, %v: %s", l, e.standing, e.end, wrong)
				}
			}
		}
	}
	if judged != len(all) {
		h.decided.add(where, "%d of %d proposals have a finding", judged, len(all))
	}
	h.secrets += judged
}

func (h *heldNames) compare(text string, c counsel, id string, m modelOf, e modelled, tree any) {
	h.kinds[e.standing.String()+", "+e.end.String()]++
	bad := func(what string, is, want any) {
		h.decided.add(text+fmt.Sprintf("\n# %s: the verdict has %v, the enumeration %v\n", id, is, want), "%v, %v: %s", e.standing, e.end, what)
	}
	v, n := namesHeld(c.verdict)
	offered := slices.ContainsFunc(c.offers, func(o offer) bool { return givesName(o, tree, id) })
	if h.ends["offers"]++; offered != (e.standing == modelSafe) {
		bad("whether the name is offered", offered, e.standing == modelSafe)
	}
	if e.standing == modelSafe {
		if n > 0 {
			bad("something is against a safe name", v.standing, "nothing")
		}
		return
	}
	if n != 1 {
		bad("how many reasons are about names", n, 1)
		return
	}

	var have []foundConflict
	for _, one := range v.conflicts {
		have = append(have, foundConflict{one.entry, one.setting, one.taker.id, one.standing, othersOf(asOrigins(one.owners), one.taker.id)})
	}
	want := m.conflictsOf(id)
	h.conflicts, h.most = h.conflicts+len(want), max(h.most, len(want))
	if !slices.Equal(have, want) { // the order is part of it
		h.whole.add(text+fmt.Sprintf("\n# %s: the verdict has %v, the enumeration %v\n", id, have, want), "%v: the conflicts are others", e.standing)
	}

	if h.ends["standings"]++; v.standing != standingOfModel[e.standing] {
		bad("the standing", v.standing, e.standing)
		return
	}
	switch e.standing {
	case modelFixed, modelContested:
		h.ends["decisive conflicts"]++
		if !isFirst(v.decisive, e.deciding, e.standing == modelFixed) || v.decisive.standing != v.standing {
			bad("the conflict that decides", v.decisive, e)
		}
		if owner := origin(v.decisive.owner()); e.standing == modelFixed && m.leaves(owner) {
			bad("the owner is one that leaves the name", owner, e.owner)
		}
	case modelTogether:
		if v.chain == nil {
			bad("no end", nil, e.end)
			return
		}
		h.ends["what is beside"]++
		switch b := besideOf(v.chain); {
		case (b != nil) != (e.beside != nil):
			bad("whether another proposal is beside the group", b, e.beside)
		case b != nil && (pairOf(*b) != firstOf(*e.beside) || b.standing != isContested):
			bad("which proposal is beside the group", *b, *e.beside)
		case b != nil:
			h.ends["proposals beside"]++
		}
		if h.ends["ends"]++; v.chain.end != m.endOf(id, e) {
			bad("the end", v.chain.end, m.endOf(id, e))
			return
		}
		if len(e.deciding) == 0 {
			return
		}
		if h.ends["conflicts at the end"]++; !isFirst(v.chain.at, e.deciding, e.end == modelEndsBlocked) {
			bad("what decides the end", v.chain.at, e)
		}
	}
}

// TestDecisionVerdictOfFilesByHand: the files of which the enumeration was worked out by hand.
func TestDecisionVerdictOfFilesByHand(t *testing.T) {
	h := newHeldNames()
	for name, text := range map[string]string{
		"four that hold a name, and the last has nowhere to go": decisionExample,
		"the same with a free end":                              strings.Replace(decisionExample, "name: NEXT4", "name: FREE", 1),
		"a swap":                                                "entries: {api: {uses: [a, b]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: A}}",
		"a ring and one that leads into it":                     "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: B}, b: {path: A}, c: {path: A}}",
		"a swap apart in two entries":                           "entries: {api: {uses: [a, b]}, web: {uses: [a]}}\nsecrets: {a: {path: B}, b: {path: A}}",
		"kept, beside one that leaves":                          "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X}}",
		"kept in one entry and left in another":                 "entries: {api: {uses: [a, b]}, web: {uses: [a, c]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X}}",
		"two that ask":                                          "entries: {api: {uses: [a, b]}}\nsecrets: {a: {path: X}, b: {path: X}}",
		"two that ask in entries of their own":                  "entries: {api: {uses: [a]}, web: {uses: [b]}}\nsecrets: {a: {path: X}, b: {path: X}}",
		"a chain to a name that another asks for":               "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: B}, b: {path: X}, c: {path: X}}",
		"a chain to an entry of its own":                        "entries: {api: {uses: [a, b]}, web: {uses: [b, c]}}\nsecrets: {a: {path: B}, b: {path: C}, c: {}}",
		"two that wait for one":                                 "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: X}, b: {path: X}, c: {name: X, path: Y}}",
		"two of a chain that take one name":                     "entries: {api: {uses: [a, b, c]}, web: {uses: [b, c]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X, path: Y}}",
		"three of a chain that take one name":                   "entries: {api: {uses: [a, b, c, d]}}\nsecrets: {a: {path: X}, d: {name: X, path: Y}, c: {name: X, path: Y}, b: {name: X, path: Y}}",
		"three that take a name which a fourth leaves":          "entries: {api: {uses: [a, b, c, d, e]}}\nsecrets: {a: {path: X}, d: {name: X, path: Y}, c: {name: X, path: Y}, b: {name: X, path: Y}, e: {name: Y, path: Z}}",
		"one that leads into a swap":                            "entries: {api: {uses: [a, d]}, web: {uses: [a, c]}}\nsecrets: {a: {name: D, path: C}, c: {path: D}, d: {name: HELD, path: D}}",
		"one that is blocked, and waits for another that is":    "entries: {api: {uses: [a, b, c, f]}, web: {uses: [b, d]}}\nsecrets: {a: {path: B}, b: {path: NEXT}, c: {}, d: {name: NEXT}, f: {name: NEXT, path: C}}",
		"a name that comes twice already":                       "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {name: X}, b: {name: X, path: Y}, c: {path: Z}}",
		"a path that says what is so already":                   "entries: {api: {uses: [a, b]}}\nsecrets: {a: {path: A}, b: {name: C, path: C}}",
		"a resource that has the name":                          "entries: {api: {uses: [a, c]}}\nresources: {c: {type: cache}}\nsecrets: {a: {path: REDIS_URL}}",
	} {
		h.look(t, name, text)
	}
	h.report(t)
	if h.files != 20 || h.secrets < 30 || h.ends["ends"] < 8 {
		t.Error("too few to show anything")
	}
}

// TestDecisionVerdictOfManyBindings: how many bindings there are, and where the one that decides
// stands among them, how long a chain is, and how many leave a name that something keeps.
func TestDecisionVerdictOfManyBindings(t *testing.T) {
	h := newHeldNames()
	var files []oldFile
	add := func(name, text string) { files = append(files, oldFile{name, text}) }
	for _, l := range layouts {
		for _, n := range numbersOfBindings {
			for _, at := range placesAmong(n) {
				for _, end := range []tailOfBinding{tailFree, tailKept, tailContested, tailInRing, tailAsked} {
					add(fmt.Sprintf("%s, %d bindings, number %d", l.name, n, at), l.text(n, map[int]tailOfBinding{at: end}))
				}
			}
		}
		for _, ends := range []map[int]tailOfBinding{
			{1: tailContested, 5: tailKept}, {1: tailKept, 5: tailContested}, {1: tailContested, 2: tailContested, 3: tailContested, 4: tailContested, 12: tailKept},
			{1: tailInRing, 5: tailKept}, {4: tailKept, 11: tailKept}, {1: tailInRing, 12: tailContested}, {12: tailInRing},
			{1: tailAsked, 5: tailKept}, {1: tailAsked, 5: tailContested}, {1: tailContested, 5: tailAsked}, {3: tailAsked, 11: tailAsked}, {1: tailInRing, 12: tailAsked},
		} {
			add(l.name+", several ends", l.text(12, ends))
		}
	}
	for links := 2; links <= 40; links++ {
		for _, end := range []tailOfBinding{tailKept, tailContested, tailFree, tailInRing, tailAsked} {
			add(fmt.Sprintf("%d links", links), chainOf(links, end))
		}
	}
	for _, leaving := range []int{0, 1, 2, 3, 9, 10, 11, 12, 50} {
		for _, keepers := range []string{"a-first", "s0-middle", "z-last", "a-first, z-last"} {
			secrets := repeatedly("secrets:\n  start: {from: env, path: HELD}\n", "  s#: {from: env, name: HELD, path: FREE_#}\n", leaving)
			for _, keeper := range strings.Split(keepers, ", ") {
				secrets += "  " + keeper + ": {from: env, name: HELD}\n"
			}
			add(fmt.Sprintf("%d that leave, and %s", leaving, keepers),
				"name: s\nentries: {api: {uses: ["+repeatedly("start", ", s#", leaving)+", "+keepers+"]}}\n"+secrets+placedAlike([]string{"api"}))
		}
	}
	for _, file := range someOf(files) {
		h.look(t, file.name, file.text)
	}
	h.report(t)
	if h.files < 600/oneIn || h.ends["conflicts at the end"] < 400/oneIn || h.ends["decisive conflicts"] < 300/oneIn {
		t.Error("too few to show anything")
	}
}

// TestDecisionVerdictOfWhatIsUnread: the enumeration has no such files, so what the end is to be
// is written here.
func TestDecisionVerdictOfWhatIsUnread(t *testing.T) {
	compared := 0
	for _, l := range layouts {
		for _, n := range numbersOfBindings {
			for _, at := range placesAmong(n) {
				text := l.text(n, map[int]tailOfBinding{at: tailUnread})
				v, there := namesHeld(told(t, checked(t, text), pathOf("start")).verdict)
				if there != 1 || v.standing != needsTogether || len(v.conflicts) != len(newModel(t, read(t, text).Tree).conflictsOf("start")) {
					t.Errorf("%s, %d bindings, number %d: %d reasons, %+v", l.name, n, at, there, v)
					continue
				}
				if want := (unreadCause{thing{"resources", "odd"}, byNames}); v.chain == nil || v.chain.end != endsUnknown || v.chain.unread != want {
					t.Errorf("%s, %d bindings, number %d: the end is %+v, want %+v", l.name, n, at, v.chain, want)
				}
				compared++
			}
		}
	}
	t.Logf("%d compared", compared)
	if compared < 100 {
		t.Error("too few to show anything")
	}
}

// TestDecisionVerdictIsWhole: sixty conflicts of one proposal are all there, of each standing and
// of all of them mixed.
func TestDecisionVerdictIsWhole(t *testing.T) {
	const many = 60
	h := newHeldNames()
	owner := []string{"  o#: {from: env, name: HELD}\n", "  o#: {from: env, name: HELD, path: FREE_#}\n", "  o#: {from: env, path: HELD}\n"}
	for kind := range 4 {
		entries, secrets, placed := "", "  start: {from: env, path: HELD}\n", []string{}
		for i := range many {
			of := kind
			if kind == 3 {
				of = i % 3
			}
			number := fmt.Sprintf("%02d", (i*37)%many) // so that nothing is written in order
			entries += "  e" + number + ": {uses: [start, o" + number + "]}\n"
			secrets += strings.ReplaceAll(owner[of], "#", number)
			placed = append(placed, "e"+number)
		}
		text := "name: s\nentries:\n" + entries + "secrets:\n" + secrets + placedAlike(placed)
		h.look(t, fmt.Sprintf("kind %d", kind), text)
		if v, _ := namesHeld(told(t, checked(t, text), pathOf("start")).verdict); v == nil || len(v.conflicts) != many {
			t.Errorf("kind %d: not %d conflicts but %+v", kind, many, v)
		}
	}
	h.report(t)
	if h.most != many {
		t.Errorf("the enumeration has at most %d", h.most)
	}
}

// TestDecisionVerdictSearch compares the files that TestDecisionSearch makes.
func TestDecisionVerdictSearch(t *testing.T) {
	r, h := rand.New(rand.NewSource(83)), newHeldNames()
	for range filesOfDecisions {
		if text := familyFile(r); formerPlan(text) != nil {
			h.look(t, "made", text)
		}
	}
	h.report(t)
	if h.files < filesOfDecisions*3/4 || h.secrets < h.files || h.conflicts < h.files || h.ends["ends"] < h.files/10 || h.ends["decisive conflicts"] < h.files/4 {
		t.Error("too few to show anything")
	}
}

// filesOfAllKinds are files with findings of every row: the cases, the fixtures, two rows in
// one file, and files that are made.
func filesOfAllKinds(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, f := range oldFiles(t) {
		out = append(out, f.text)
	}
	var two [][2]string
	rows := sortedKeys(parts)
	for i, a := range rows {
		for _, b := range rows[i:] {
			two = append(two, [2]string{a, b})
		}
	}
	for _, one := range someOf(two) {
		out = append(out, inOne(t, partOf(one[0], "1"), partOf(one[1], "1")))
	}
	m := maker{rand.New(rand.NewSource(89))}
	for i := range filesOfDecisions / 4 {
		text, _ := m.accepted(t, i%2 == 0)
		out = append(out, text, familyFile(m.Rand))
	}
	return out
}

// verdictsByPlace are the verdicts of a file by the finding.
func verdictsByPlace(s step) map[string]verdict {
	out := map[string]verdict{}
	for i, f := range s.found {
		out[f.row.id+" "+f.exact()+" "+f.entry] = s.told[i].verdict
	}
	return out
}

// sameVerdict says whether two verdicts are the same but for whether another finding asks for what is
// beside a group, which goes by the findings that a call returns.
func sameVerdict(a, b verdict) bool {
	if !reflect.DeepEqual(apartFromOrder(a), apartFromOrder(b)) {
		return false
	}
	for i, r := range a.reasons {
		if r.names == nil || r.names.chain == nil {
			continue
		}
		one, other := r.names.chain, b.reasons[i].names.chain
		if !reflect.DeepEqual(besideOf(one), besideOf(other)) || besideWith(one) != besideWith(other) || besideDetail(one) != besideDetail(other) {
			return false
		}
	}
	return true
}

// differing are the rows of the findings that have not the same verdict.
func differing(a, b map[string]verdict) string {
	var out []string
	for _, key := range sortedKeys(a) {
		if !sameVerdict(a[key], b[key]) {
			out = append(out, strings.Fields(key)[0])
		}
	}
	if len(a) != len(b) {
		out = append(out, "how many there are")
	}
	return strings.Join(slices.Compact(out), ", ")
}

// TestDecisionVerdictIsTheSameEachTime: a map is walked in another order each time, and nothing
// that is decided, and no count of steps, follows from that.
func TestDecisionVerdictIsTheSameEachTime(t *testing.T) {
	var w wrongs
	files, findings := filesOfAllKinds(t), 0
	for _, text := range files {
		first := checked(t, text)
		findings += len(first.found)
		for range 5 {
			again := checked(t, text)
			if other := differing(verdictsByPlace(first), verdictsByPlace(again)); other != "" {
				w.add(text, "another verdict of %s", other)
			}
			if first.f.work.left != again.f.work.left {
				w.add(text, "another count of steps")
			}
		}
	}
	t.Logf("%d files, %d findings, 5 times again", len(files), findings)
	if findings < len(files) {
		t.Error("too few to show anything")
	}
	w.report(t)
}

// withOtherWords does something while every row says something else: its rule and its advice, and
// its message where that is asked for. The edits, the questions and the names stay.
func withOtherWords(messages bool, do func()) {
	other := phraseOf("other words")
	for _, r := range append([]*row{&unknownKey}, table...) {
		was, advise := *r, r.advise
		defer func() { *r = was }()
		r.rule = "another rule"
		if messages {
			r.message, r.named = "another message", nil
		}
		r.advise = func(f *file, h hit) advice {
			a := advise(f, h)
			a.before, a.after, a.open = other, other, other
			a.offers = slices.Clone(a.offers)
			for i := range a.offers {
				a.offers[i].words = other
			}
			if a.notice != nil {
				a.notice = &notice{overlapping: a.notice.overlapping, found: other, end: other, otherwise: other}
			}
			return a
		}
	}
	do()
}

// TestDecisionVerdictWithOtherWords: what is decided is the same whatever the rows say. The
// message is apart from the rest, since the public order of the findings goes by it last.
func TestDecisionVerdictWithOtherWords(t *testing.T) {
	files := filesOfAllKinds(t)
	var before []map[string]verdict
	var steps []int
	for _, text := range files {
		s := checked(t, text)
		before, steps = append(before, verdictsByPlace(s)), append(steps, s.f.work.left)
	}
	for _, messages := range []bool{false, true} {
		t.Run(map[bool]string{false: "the advice", true: "the message as well"}[messages], func(t *testing.T) {
			var w wrongs
			findings, moved := 0, 0
			withOtherWords(messages, func() {
				for i, text := range files {
					s := checked(t, text)
					findings += len(s.found)
					was, is := before[i], verdictsByPlace(s)
					if other := differing(was, is); other != "" {
						w.add(text, "another verdict of %s", other)
					}
					if s.f.work.left != steps[i] {
						moved++
					}
				}
			})
			t.Logf("%d files, %d findings, %d with another count of steps", len(files), findings, moved)
			if !messages && moved > 0 {
				t.Error("the words take steps")
			}
			w.report(t)
		})
	}
	if again := checked(t, decisionExample); again.found[0].diagnostic.Message == "another message" {
		t.Error("the rows are not put back")
	}
}

// TestDecisionVerdictOfFindingsAtOnePlace: findings at one place are put in order by their message, and
// a message can have the name of an entry. Which of them comes first decides nothing.
func TestDecisionVerdictOfFindingsAtOnePlace(t *testing.T) {
	var w wrongs
	tied, apart := 0, 0
	for _, text := range filesOfAllKinds(t) {
		s := checked(t, text)
		var hits []hit
		for _, f := range s.found {
			hits = append(hits, f.hit)
		}
		at := func(i int) diag.Diagnostic {
			d := s.found[i].diagnostic
			d.Message, d.Hint, d.Pointer = "", "", ""
			return d
		}
		// The findings of one place and one code, the last of them first.
		order := make([]int, len(hits))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Or(diag.Order(at(a), at(b)), cmp.Compare(b, a)) })
		if slices.IsSorted(order) {
			continue
		}
		tied++
		turned := make([]hit, len(hits))
		for i, n := range order {
			turned[i] = hits[n]
		}
		f := fileOf(t, text)
		counsels := f.meet(turned)
		for i, n := range order {
			if !sameVerdict(counsels[i].verdict, s.told[n].verdict) {
				apart++
				w.add(text, "another verdict of %s", s.found[n].row.id)
			}
		}
	}
	t.Logf("%d files have several findings of one code at one place", tied)
	w.report(t)
}

// TestDecisionVerdictNamesNoWords reads the sources: what finds the facts and what decides uses
// nothing of what tells, and no limit of it.
func TestDecisionVerdictNamesNoWords(t *testing.T) {
	telling := map[string]bool{"maxListed": true, "mostTold": true, "the": true, "listed": true, "listItems": true, "quote": true, "quoted": true, "join": true}
	parse := func(path string) *ast.File {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for _, path := range []string{"say.go", "say_names.go", "phrase.go"} {
		for _, d := range parse(path).Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if strings.HasPrefix(d.Name.Name, "say") || strings.HasPrefix(d.Name.Name, "tell") || d.Recv == nil {
					telling[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						telling[s.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range s.Names {
							telling[n.Name] = true
						}
					}
				}
			}
		}
	}
	usedIn := func(path string) []string {
		used := map[string]bool{}
		ast.Inspect(parse(path), func(n ast.Node) bool {
			// A method that is called join is another one than the function that makes a list of words.
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "join" {
					n.Sel = ast.NewIdent("_")
				}
			case *ast.FuncDecl:
				if n.Recv != nil && n.Name.Name == "join" {
					n.Name = ast.NewIdent("_")
				}
			}
			if id, is := n.(*ast.Ident); is && telling[id.Name] {
				used[id.Name] = true
			}
			return true
		})
		return sortedKeys(used)
	}
	if !slices.Contains(usedIn("counsel.go"), "shown") {
		t.Error("the limit that the counsel tells with is not seen")
	}
	// These hold words for the findings, or put them together. Every other file is looked at.
	withWords := regexp.MustCompile(`^(advice|counsel|pairs|phrase|rename|run|words|rows_\w+|say|say_\w+)\.go$`)
	looked := 0
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") || withWords.MatchString(path) {
			continue
		}
		looked++
		if used := usedIn(path); len(used) > 0 {
			t.Errorf("%s uses %q", path, used)
		}
	}
	if looked < 12 {
		t.Error("too few to show anything")
	}
	t.Logf("%d files, %d names of what tells", looked, len(telling))
}

// TestDecisionVerdictToldOfManyEntries: many entries have the same against one proposal, and what
// decides is still told of one of them by its name.
func TestDecisionVerdictToldOfManyEntries(t *testing.T) {
	h := newHeldNames()
	for _, n := range []int{1, 2, 10, 11, 12, 40} {
		for name, secrets := range map[string]string{
			"kept":                 "  other: {from: env, name: HELD}\n",
			"asked for":            "  other: {from: env, path: HELD}\n",
			"left":                 "  other: {from: env, name: HELD, path: FREE}\n",
			"left, and next kept":  "  other: {from: env, name: HELD, path: MORE}\n  more: {from: env, name: MORE}\n",
			"left, and next asked": "  other: {from: env, name: HELD, path: MORE}\n  more: {from: env, path: MORE}\n",
		} {
			uses, placed := "start, other", []string{}
			if strings.Contains(secrets, "  more:") {
				uses += ", more"
			}
			for i := range n {
				placed = append(placed, fmt.Sprintf("e%d", i))
			}
			h.look(t, fmt.Sprintf("%d entries, %s", n, name), "name: s\n"+repeatedly("entries:\n", "  e#: {uses: ["+uses+"]}\n", n)+
				"secrets:\n  start: {from: env, path: HELD}\n"+secrets+placedAlike(placed))
		}
	}
	h.report(t)
	if h.files != 30 {
		t.Error("too few to show anything")
	}
}

// TestDecisionVerdictInTheOrderOfTheRows: the hints of a file that states its version are decided
// on the findings as the rows give them, and those of a file without one in the public order. Both
// are to say the same.
func TestDecisionVerdictInTheOrderOfTheRows(t *testing.T) {
	var w wrongs
	files := filesOfAllKinds(t)
	for _, text := range files {
		s, f := checked(t, text), fileOf(t, text)
		var hits []hit
		f.run(all, func(h hit) { hits = append(hits, h) })
		again := step{f: f}
		for i, c := range f.meet(hits) {
			again.found, again.told = append(again.found, finding{hit: hits[i]}), append(again.told, c)
		}
		if other := differing(verdictsByPlace(s), verdictsByPlace(again)); other != "" {
			w.add(text, "another verdict of %s", other)
		}
	}
	t.Logf("%d files", len(files))
	w.report(t)
}
