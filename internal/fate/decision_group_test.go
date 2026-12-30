package fate

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// The files here are made by hand, each for one thing that decides what belongs to a group.

// routeOfTheOther is a file in which one secret would meet another only after a wagon has brought it.
const routeOfTheOther = `name: s
entries: {main: {path: m, uses: [start, mid]}, api: {path: a, uses: [other, start]}}
secrets:
  start: {from: env, path: MID}
  mid: {from: env, path: X}
  other: {from: env, name: MID, path: X}
seams: {W: {impl: x, path: a, uses: [mid]}}
targets: {dev: {runtime: docker-compose, entries: {main: container, api: container}}}
`

// reasonThatGoes is a file in which the wagon brings s under a name that v has. What t, which it brings
// too, leads to gives s another name, and v can stay as it is.
const reasonThatGoes = `name: sample
entries:
  api: {path: a, uses: [v, w, k]}
  left: {path: b, uses: [w, u]}
  right: {path: c, uses: [u, s]}
secrets:
  v: {from: env, name: X, path: TAKEN}
  w: {from: env, name: Y, path: Z}
  u: {from: env, name: Z, path: X}
  s: {from: env, name: X, path: FREE}
  t: {from: env, name: Y}
  k: {from: env, name: TAKEN}
seams: {Render: {impl: x, path: a, uses: [s, t]}}
targets: {dev: {runtime: docker-compose, entries: {api: container, left: container, right: container}}}
`

// keptBehindAWagon is a file in which a secret gets a name that another one keeps in an entry, to which
// only a wagon would bring it.
const keptBehindAWagon = `name: s
entries: {api: {path: a, uses: [k]}, left: {uses: [start, m]}}
secrets: {start: {from: env, path: HELD}, m: {from: env, name: HELD, path: N}, k: {from: env, name: N}}
seams: {W: {impl: x, path: a, uses: [m]}}
` + placedAPI

// oneOfFive is a file in which the search for a group goes to and fro. That w leaves its name asks v to
// do so, and what v leads to gives t another name, for which alone w was to leave it.
const oneOfFive = `name: s
entries: {api: {path: a, uses: [v, w]}, e2: {uses: [v, v2]}, e3: {uses: [v2, t]}, f: {uses: [w, s]}}
secrets:
  s: {from: env, name: X, path: P}
  t: {from: env, name: Y, path: Q}
  v: {from: env, name: X, path: V2}
  v2: {from: env, name: V2, path: Y}
  w: {from: env, name: Y, path: X}
seams: {W: {impl: x, path: a, uses: [s, t]}}
` + placedAPI

// oneOfSeven has two more in the chain behind v.
var oneOfSeven = strings.NewReplacer("e3: {uses: [v2, t]}", "g3: {uses: [v2, v3]}, g4: {uses: [v3, v4]}, e3: {uses: [v4, t]}",
	"  v2: {from: env, name: V2, path: Y}\n", "  v2: {from: env, name: V2, path: V3}\n  v3: {from: env, name: V3, path: V4}\n  v4: {from: env, name: V4, path: Y}\n").Replace(oneOfFive)

// The four files here have a wagon that brings two things, each of which takes a name that another one
// has: that one is to move, unless the thing itself moves first, which the other of the two leads to.
const decAlternatives = `name: s
seams: {W: {impl: x, path: a, uses: [s0, s1]}}
entries:
  api: {path: a, uses: [w0, w1]}
  l0: {uses: [w0, u0]}
  m0: {uses: [u0, s1]}
  l1: {uses: [w1, u1]}
  m1: {uses: [u1, s0]}
secrets:
  s0: {from: env, name: Y0, path: F0}
  w0: {from: env, name: Y0, path: Z0}
  u0: {from: env, name: Z0, path: Y1}
  s1: {from: env, name: Y1, path: F1}
  w1: {from: env, name: Y1, path: Z1}
  u1: {from: env, name: Z1, path: Y0}
` + placedAPI

var (
	// That s1 moves asks for s0, so only one of the two is left.
	decOneAlternative = strings.NewReplacer("path: F1", "path: Y0", "secrets:", "  cross: {uses: [s1, s0]}\nsecrets:").Replace(decAlternatives)
	decOneAndATail    = strings.NewReplacer("secrets:", "  tail: {uses: [w0, v]}\nsecrets:\n  v: {from: env, name: Z0, path: OUT}").Replace(decOneAlternative)
	decTwoLinked      = strings.NewReplacer("uses: [s0, s1]", "uses: [s0, s1, s2]", "uses: [w0, w1]", "uses: [w0, w1, w2]",
		"secrets:", `  l2: {uses: [w2, u2]}
  m2: {uses: [u2, s2]}
  l02: {uses: [w0, v]}
  m02: {uses: [v, s2]}
secrets:
  s2: {from: env, name: Y2, path: F2}
  w2: {from: env, name: Y2, path: Z2}
  u2: {from: env, name: Z2, path: Y2}
  v: {from: env, name: Z0, path: Y2}`).Replace(decAlternatives)
)

// decPossibleRing is a chain of four whose third would meet the first where only V brings it.
const decPossibleRing = `name: s
seams: {V: {impl: x, path: r, uses: [a]}}
entries:
  back: {path: r, uses: [b]}
  l0: {uses: [b, d0]}
  m0: {uses: [d0, a]}
  l1: {uses: [a, d1]}
secrets:
  b: {from: env, name: Y1, path: Y0}
  a: {from: env, name: Y2, path: Y1}
  d0: {from: env, name: Y0, path: Y2}
  d1: {from: env, name: Y1, path: Y3}
targets: {dev: {runtime: docker-compose, entries: {back: container}}}
`

// decRingBeside has two more that wait for each other, and b leads to one of them.
var decRingBeside = strings.NewReplacer("secrets:", `  k0: {uses: [b, p]}
  k1: {uses: [p, q]}
secrets:
  p: {from: env, name: Y0, path: Q}
  q: {from: env, name: Q, path: Y0}`).Replace(decPossibleRing)

// handGroup is what is worked out by hand of one finding. No group stands for one that is not settled.
type handGroup struct {
	root       string
	group      []string
	end        ending
	at, beside [4]string // as in workedOut
	with       outsideAct
	fixed      bool
	moot       []cell
	why        int // why it is not settled
}

// pair is what is written beside the group. What a resource gives here is its key.
func (w handGroup) pair() pairAt {
	p := writtenPair(w.beside)
	if w.with.section == "resources" {
		p.taker = origin{"resources", p.taker.id, "access_key_id"}
	}
	return p
}

func allPaths(ids string) (out []string) {
	for _, id := range strings.Fields(ids) {
		out = append(out, "/secrets/"+id+"/path")
	}
	return out
}

const placedAPI = "targets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"

var handGroups = []struct {
	name, text string
	ids        string // those that are turned round
	of         []handGroup
}{
	{"what would meet it comes by a wagon", routeOfTheOther, "mid other start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("mid other start"), beside: [4]string{"api", "X", "mid", "other"}, with: outsideAct{true, "secrets", "mid", "api"}},
	}},
	{"a later change takes a reason away", reasonThatGoes, "k s t u v w", []handGroup{
		{root: "/seams/Render/uses", group: append(allPaths("s u w"), "/seams/Render/uses"), moot: []cell{{"api", "X"}}},
	}},
	{"two that swap their names", "name: s\nentries: {api: {uses: [a, b]}}\nsecrets: {a: {from: env, name: X, path: Y}, b: {from: env, name: Y, path: X}}\n" + placedAPI, "a b", []handGroup{
		{root: "/secrets/a/path", group: allPaths("a b"), end: endsInRing},
		{root: "/secrets/b/path", group: allPaths("a b"), end: endsInRing},
	}},
	{"two ways that meet again", `name: s
entries: {api: {uses: [start, l, n]}, right: {uses: [start, r, n]}}
secrets: {start: {from: env, path: H}, l: {from: env, name: H, path: N}, r: {from: env, name: H, path: N}, n: {from: env, path: FREE}}
` + placedAPI, "l n r start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("l n r start")},
		{root: "/secrets/l/path", group: allPaths("l n")},
	}},
	{"pairs of others under one name", `name: s
entries: {api: {uses: [a, b, c]}}
secrets: {a: {from: env, path: B}, b: {from: env, path: FREE}, c: {from: env, path: B}}
` + placedAPI, "a b c", []handGroup{
		{root: "/secrets/a/path", group: allPaths("a b"), beside: [4]string{"api", "B", "c", "a"}, with: outsideAct{false, "secrets", "c", ""}},
	}},
	{"a thing that two wagons bring", `name: s
entries: {api: {path: a, uses: [h]}, left: {uses: [start, m]}}
secrets: {start: {from: env, path: HELD}, m: {from: env, name: HELD, path: N}, h: {from: env, name: N, path: FREE}}
seams: {V: {impl: x, path: a, uses: [m]}, W: {impl: x, path: a, uses: [m]}}
` + placedAPI, "h m start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("m start"), beside: [4]string{"api", "N", "m", "h"}, with: outsideAct{true, "secrets", "m", "api"}},
	}},
	{"a wagon brings it to one that keeps the name", keptBehindAWagon, "k m start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("m start"), beside: [4]string{"api", "N", "m", "k"}, with: outsideAct{true, "secrets", "m", "api"}, fixed: true},
	}},
	{"one change gives a name and takes one away", `name: s
entries: {api: {uses: [x1, r]}, cron: {uses: [x2]}}
secrets: {r: {from: env, name: REDIS_URL, path: X1_URL}}
resources: {x1: {type: cache}, x2: {type: cache}}
` + strings.Replace(placedAPI, "container", "container, cron: container", 1), "", []handGroup{
		{root: "/secrets/r/path", group: append(allPaths("r"), "/resources/x1"), end: endsInRing},
		{root: "/resources/x1", group: append(allPaths("r"), "/resources/x1"), end: endsInRing},
	}},
	{"two sets could be the group", `name: s
entries:
  api: {path: a, uses: [v, w]}
  e2: {uses: [v, v2]}
  e3: {uses: [v2, t]}
  f2: {uses: [w, w2]}
  f3: {uses: [w2, s]}
secrets:
  s: {from: env, name: X, path: P}
  t: {from: env, name: Y, path: Q}
  v: {from: env, name: X, path: V2}
  w: {from: env, name: Y, path: W2}
  v2: {from: env, name: V2, path: Y}
  w2: {from: env, name: W2, path: X}
seams: {W: {impl: x, path: a, uses: [s, t]}}
` + placedAPI, "s t v v2 w w2", []handGroup{{root: "/seams/W/uses", end: endsUnsettled, why: decOpenForSeveral}}},
	// The name that b would have in api is one that f gets there, which the wagon brings as well.
	{"a thing that is brought takes the name of another one", `name: s
entries: {api: {path: a, uses: [h, j]}, e2: {uses: [j, f]}, e3: {uses: [f, b]}}
secrets:
  b: {from: env, name: N, path: M}
  f: {from: env, name: F, path: N}
  h: {from: env, name: N, path: FREE}
  j: {from: env, name: T, path: F}
  t: {from: env, name: T}
seams: {W: {impl: x, path: a, uses: [b, f, t]}}
` + placedAPI, "b f h j t", []handGroup{
		{root: "/seams/W/uses", group: append(allPaths("b f h j"), "/seams/W/uses")},
	}},
	// The queue has its name in api by a trigger, whatever the wagon brings.
	{"a thing that is there by a trigger is brought", `name: s
entries: {api: {path: a, uses: [s], triggers: [{queue: {from: queue}}]}}
secrets: {s: {from: env, name: QUEUE_URL, path: FREE}}
resources: {queue: {type: queue}}
seams: {W: {impl: x, path: a, uses: [queue]}}
` + placedAPI, "", []handGroup{
		{root: "/seams/W/uses", group: []string{"/seams/W/uses"}},
	}},
	{"one set is left of what is in question", oneOfFive, "s t v v2 w", []handGroup{
		{root: "/seams/W/uses", group: append(allPaths("t v v2"), "/seams/W/uses"), beside: [4]string{"api", "X", "w", "s"}, with: outsideAct{false, "secrets", "w", ""}, moot: []cell{{"api", "Y"}}},
	}},
	{"one set is left of too many", oneOfSeven, "s t v v2 v3 v4 w", []handGroup{{root: "/seams/W/uses", end: endsUnsettled, why: decOpenForMany}}},
	// By six in question and by seven: with one more behind it that has no part in the group, nothing is settled.
	{"six in question, two sets", decAlternatives, "s0 s1 u0 u1 w0 w1", []handGroup{{root: decWagon, end: endsUnsettled, why: decOpenForSeveral}}},
	{"six in question, one set", decOneAlternative, "s0 s1 u0 u1 w0 w1", []handGroup{
		{root: decWagon, group: append(allPaths("s0 w1 u1"), decWagon), beside: [4]string{"api", "Y0", "s1", "w0"}, with: outsideAct{false, "secrets", "s1", ""}, moot: []cell{{"api", "Y0"}}},
	}},
	{"seven in question, one set", decOneAndATail, "s0 s1 u0 u1 v w0 w1", []handGroup{{root: decWagon, end: endsUnsettled, why: decOpenForMany}}},
	{"ten in question, one set", decTwoLinked, "s0 s1 s2 u0 u1 u2 v w0 w1 w2", []handGroup{{root: decWagon, end: endsUnsettled, why: decOpenForMany}}},
	// b leads to d0, a and d1. Only with the offer of V would a lead back to b.
	{"a ring that could be and is not", decPossibleRing, "a b d0 d1", []handGroup{{root: "/secrets/b/path", group: allPaths("a b d0 d1")}}},
	{"a ring beside one that could be", decRingBeside, "a b d0 d1 p q", []handGroup{{root: "/secrets/b/path", group: allPaths("a b d0 d1 p q"), end: endsInRing}}},
	// The default gives g its key, which s has now and leaves for the one of f. That f has it takes both words:
	// what the target says of it, which another finding takes out, and the default, which is in the group.
	{"a pair that needs a change beside the group and one of it", decTwoWords("f, g, s", "  s: {from: env, name: G_KEY, path: F_KEY}\n", decKeyOf("f", "F_KEY")+decKeyOf("g", "G_KEY"), "by-id", "f: by-id"), "", []handGroup{
		{root: decTheDefault, group: append(allPaths("s"), decTheDefault), beside: [4]string{"api", "F_KEY", "f", "s"}, with: outsideAct{false, "resources", "f", ""}},
	}},
	{"the same where the resource has the other word", decTwoWords("g, q, s", "  s: {from: env, name: G_KEY, path: F_KEY}\n", strings.Replace(decKeyOf("q", "F_KEY"), "bucket, ", "bucket, composition: by-id, ", 1)+decKeyOf("g", "G_KEY"), "by-id", ""), "", []handGroup{
		{root: decTheDefault, group: append(allPaths("s"), decTheDefault), beside: [4]string{"api", "F_KEY", "q", "s"}, with: outsideAct{false, "resources", "q", ""}},
	}},
	// The default alone gives f no key, so h has not to leave its name for it.
	{"a pair with one that has the name now", decTwoWords("f, h", "  h: {from: env, name: F_KEY, path: AWAY}\n", decKeyOf("f", "F_KEY"), "by-id", "f: by-id"), "", []handGroup{
		{root: decTheDefault, group: []string{decTheDefault}, beside: [4]string{"api", "F_KEY", "f", "h"}, with: outsideAct{false, "resources", "f", ""}, moot: []cell{{"api", "F_KEY"}}},
	}},
	// Each of the two words is a change beside the group, and with one of them f has no key.
	{"a pair that needs two changes beside the group", decTwoWords("f, start, m", "  start: {from: env, name: START, path: HELD}\n  m: {from: env, name: HELD, path: F_KEY}\n", decKeyOf("f", "F_KEY"), "by-id", "f: by-id"), "m start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("m start")},
	}},
	{"the same with one word", decTwoWords("f, start, m", "  start: {from: env, name: START, path: HELD}\n  m: {from: env, name: HELD, path: F_KEY}\n", decKeyOf("f", "F_KEY"), "by-id", ""), "m start", []handGroup{
		{root: "/secrets/start/path", group: allPaths("m start"), beside: [4]string{"api", "F_KEY", "f", "m"}, with: outsideAct{false, "resources", "f", ""}},
	}},
	{"no set can be the group", `name: s
entries: {api: {path: a, uses: [v]}, e2: {uses: [v, u]}, e3: {uses: [u, s]}}
secrets: {s: {from: env, name: X, path: FREE}, v: {from: env, name: X, path: Y}, u: {from: env, name: Y, path: X}}
seams: {W: {impl: x, path: a, uses: [s]}}
` + placedAPI, "s u v", []handGroup{{root: "/seams/W/uses", end: endsUnsettled, why: decOpenForNone}}},
}

var unnamed = regexp.MustCompile(`(\w+): \{from: env([,}])( path)?`)

// withNames writes the name of each secret that has the one of its id.
func withNames(text string) string {
	return unnamed.ReplaceAllStringFunc(text, func(head string) string {
		part := unnamed.FindStringSubmatch(head)
		if part[2] == "," && part[3] == "" {
			return head // its name is written
		}
		return part[1] + ": {from: env, name: " + strings.ToUpper(part[1]) + part[2] + part[3]
	})
}

// turnedRound gives the ids of a file the opposite order: the first gets the id of the last.
// Each keeps its name, which is written where the id was enough for it.
func turnedRound(text, ids string) string {
	all := strings.Fields(ids)
	return regexp.MustCompile(`\w+`).ReplaceAllStringFunc(withNames(text), func(word string) string {
		if i := slices.Index(all, word); i >= 0 {
			return all[len(all)-1-i]
		}
		return word
	})
}

// numberOfSets is how many sets are a group of the files that have none that is settled.
var numberOfSets = map[string]int{"two sets could be the group": 2, "no set can be the group": 0, "six in question, two sets": 2, "seven in question, one set": 1, "ten in question, one set": 1, "one set is left of too many": 1}

// TestDecisionGroupByHand holds each file to what is worked out by hand, and then all that is said of
// it, as it stands and with the ids in the other order, to the editor and the count.
func TestDecisionGroupByHand(t *testing.T) {
	for _, c := range handGroups {
		t.Run(c.name, func(t *testing.T) {
			if formerPlan(c.text) == nil {
				t.Fatalf("the old parser refuses\n%s", c.text)
			}
			s := checked(t, c.text)
			hand := changesByHand(t, s)
			for _, w := range c.of {
				root := hand.numberOf(w.root)
				// First the count is held to what is written, so that no fault of its own is taken for one of the verdict.
				o := hand.outcome(root)
				if got := hand.said(o.group); o.end != w.end || w.group != nil && !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(w.group))) {
					t.Fatalf("%s: counted is the group %q with the end %d, and written %q with %d", w.root, got, o.end, w.group, w.end)
				}
				if groups, _ := hand.groupsOf(root); w.end == endsUnsettled && len(groups) != numberOfSets[c.name] {
					t.Fatalf("%s: %d sets are a group", w.root, len(groups))
				}
				v, _ := namesHeld(told(t, s, hand.changes[root].finding).verdict)
				if v == nil || v.chain == nil {
					t.Errorf("%s: nothing is decided of a group", w.root)
					continue
				}
				if o.why != w.why || openWhyOf(v.chain) != w.why {
					t.Errorf("%s: open for %d, counted for %d, and written is %d", w.root, openWhyOf(v.chain), o.why, w.why)
				}
				if v.chain.end != w.end {
					t.Errorf("%s: the end is %d, and written is %d", w.root, v.chain.end, w.end)
				}
				if w.at != noPlace {
					p := pairOf(v.chain.at)
					if p.entry != w.at[0] || p.setting != w.at[1] || p.taker.id != w.at[2] || w.at[3] != "" && p.other.id != w.at[3] {
						t.Errorf("%s: the end is at %v, and written is %v", w.root, p, w.at)
					}
				}
				switch b := besideOf(v.chain); {
				case (b != nil) != (w.beside != noPlace):
					t.Errorf("%s: beside the group is %v, and written is %v", w.root, b, w.beside)
				case b == nil:
				case pairOf(*b) != w.pair() || (b.standing == hasFixedOwner) != w.fixed:
					t.Errorf("%s: beside the group is %v, and written is %v, kept %t", w.root, *b, w.beside, w.fixed)
				case besideWith(v.chain) != w.with:
					t.Errorf("%s: the change beside the group does %+v, and written is %+v", w.root, besideWith(v.chain), w.with)
				}
				if got := mootOf(v.chain); !slices.Equal(got, w.moot) {
					t.Errorf("%s: moot are %v, and written is %v", w.root, got, w.moot)
				}
			}
			for name, text := range map[string]string{"as it stands": c.text, "turned round": turnedRound(c.text, c.ids)} {
				t.Run(name, func(t *testing.T) {
					h := newHeldOutcomes()
					h.look(t, noRandom(), text, func(*handFile) string { return name })
					h.report(t)
				})
			}
		})
	}
}

// TestDecisionGroupIsTold reads the same from the hints.
func TestDecisionGroupIsTold(t *testing.T) {
	const beside = `, and if the secret "mid" is added to "uses" of the entry "api" as well, the entry "api" gets one name from the secret "mid" and from the secret "other", so decide which of them the code reads under that name`
	hint := told(t, checked(t, routeOfTheOther), pathOf("start")).hint()
	if !strings.Contains(hint, beside) || strings.Contains(hint, "not enough") || strings.Count(hint, inOneGo) != 2 {
		t.Errorf("what would meet it comes by a wagon, 2 groups: %s", hint)
	}
	const kept = `, and if the secret "m" is added to "uses" of the entry "api" as well, which another finding asks for, the entry "api" gets a name from the secret "m" that the secret "k" keeps, so decide which of these bindings changes`
	if hint := told(t, checked(t, keptBehindAWagon), pathOf("start")).hint(); !strings.Contains(hint, kept) || strings.Contains(hint, "not enough") {
		t.Errorf("a wagon brings it to one that keeps the name: %s", hint)
	}
	for _, text := range []string{reasonThatGoes, turnedRound(reasonThatGoes, "k s t u v w")} {
		hint := told(t, checked(t, text), "wagon-uses dropped /seams/Render/uses").hint()
		stays := `the secret "v"`
		if text != reasonThatGoes {
			stays = `the secret "t"`
		}
		if strings.Contains(hint, "not enough") || strings.Contains(hint, "keeps") || strings.Contains(hint, stays) {
			t.Errorf("a change that has lost its reason has a part in the hint: %s", hint)
		}
	}
	for _, c := range handGroups {
		if _, unsettled := numberOfSets[c.name]; !unsettled {
			continue
		}
		for _, text := range []string{c.text, turnedRound(c.text, c.ids)} {
			hint := told(t, checked(t, text), "wagon-uses dropped "+decWagon).hint()
			for _, wrong := range decOpenWrong(hint) {
				t.Errorf("%s: %s: %s", c.name, wrong, hint)
			}
		}
	}
}

// TestDecisionThatWaitsForAWagon: a secret whose new name meets another one only where a wagon would
// bring it is told so with that condition, and has no group.
func TestDecisionThatWaitsForAWagon(t *testing.T) {
	const text = `name: s
entries: {api: {path: a, uses: [o]}}
secrets: {s: {from: env, path: HELD}, o: {from: env, name: HELD, path: FREE}}
seams: {W: {impl: x, path: a, uses: [s]}}
` + placedAPI
	const condition = `if the secret "s" is added to "uses" of the entry "api"`
	const asked = ", which another finding asks for"
	for name, c := range map[string]struct {
		text, says string
	}{
		"the offer of the wagon is shown": {text, condition + asked + ", "},
		"it is withheld":                  {strings.Replace(strings.Replace(text, "uses: [o]", "uses: [o, k]", 1), "secrets: {", "secrets: {k: {from: env, name: S}, ", 1), condition + ", "},
	} {
		s := checked(t, c.text)
		if shown := len(told(t, s, "wagon-uses dropped /seams/W/uses").offers) > 0; shown != strings.Contains(c.says, asked) || formerPlan(c.text) == nil {
			t.Fatalf("%s: the premise does not hold", name)
		}
		of := told(t, s, pathOf("s"))
		v, _ := namesHeld(of.verdict)
		if v == nil || v.chain != nil || len(v.conflicts) != 1 || viaOf(v.conflicts[0]) == nil || *viaOf(v.conflicts[0]) != (outsideAct{true, "secrets", "s", "api"}) {
			t.Errorf("%s: %+v", name, v)
		}
		if hint := of.hint(); !strings.Contains(hint, c.says) {
			t.Errorf("%s: %s", name, hint)
		}
	}
}

// TestDecisionWithAWayThatGoes: an entry has a queue in "uses" and by two triggers, of which one is to go.
// The queue stays, and so does the name that it gives.
func TestDecisionWithAWayThatGoes(t *testing.T) {
	const ways = `, triggers: [{queue: {from: q}}, {queue: {from: q}}]`
	for name, api := range map[string]string{"in uses and by two triggers": "uses: [d, q]" + ways, "by two triggers": "uses: [d]" + ways} {
		text := "name: s\nentries: {api: {" + api + "}, left: {uses: [start, d]}}\n" +
			"secrets: {start: {from: env, path: HELD}, d: {from: env, name: HELD, path: KEPT}}\nresources: {q: {type: queue, settings: {url: KEPT}}}\n" + placedAPI
		if formerPlan(text) == nil {
			t.Fatalf("the old parser refuses\n%s", text)
		}
		s := checked(t, text)
		repeats := s.told[slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "queue-repeated" })]
		if len(repeats.offers) == 0 {
			t.Fatalf("%s: no trigger is to go", name)
		}
		for i := range 2 { // with the one that goes and without
			edits := pathsToNames(s.tree, "start", "d")
			if i == 1 {
				edits = append(edits, repeats.offers[0].edits...)
			}
			after, fault := edit.Apply(s.tree, edits...)
			if fault != nil {
				t.Fatal(*fault)
			}
			if got := originsInOrder(originsOf(t, after)["api"]["KEPT"]); len(got) != 2 || got[0].id != "q" || got[1].id != "d" {
				t.Fatalf("%s: KEPT comes from %v", name, got)
			}
		}
		v, _ := namesHeld(told(t, s, pathOf("start")).verdict)
		if v == nil || v.chain == nil || v.chain.end != endsBlocked || v.chain.at.cell != (cell{"api", "KEPT"}) || v.chain.at.taker.id != "d" || v.chain.at.owner().id != "q" {
			t.Errorf("%s: %+v", name, v)
		}
		if d, _ := namesHeld(told(t, s, pathOf("d")).verdict); d == nil || d.standing != hasFixedOwner {
			t.Errorf("%s: %+v", name, d)
		}
	}
}
