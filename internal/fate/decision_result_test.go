package fate

import (
	"slices"
	"strings"
	"testing"
)

// The files here are small enough to be worked out by hand, and what is to come out is written
// beside them. The enumeration and the counts are held to the same.

// workedOut is what is worked out of one secret. A place is an entry, a setting name, the taker and
// the other one.
type workedOut struct {
	id     string
	group  string
	end    ending
	at     [4]string
	beside [4]string
}

var noPlace [4]string

// oneOrTwo is a file in which "start" waits for d, and with "two" for b and e as well. Both d and e
// are to get X in the entry api. The secret a asks for X there and waits for nothing, and x has
// the name now and is to leave it.
func oneOrTwo(two, asked, held bool) string {
	entries, uses := "  left: {uses: [start, d]}\n", "d"
	secrets := "  start: {from: env, path: HELD}\n  d: {from: env, name: HELD, path: X}\n"
	if two {
		entries += "  right: {uses: [start, b]}\n  tail: {uses: [b, e]}\n"
		uses += ", e"
		secrets += "  b: {from: env, name: HELD, path: E}\n  e: {from: env, path: X}\n"
	}
	if asked {
		uses, secrets = uses+", a", secrets+"  a: {from: env, path: X}\n"
	}
	if held {
		uses, secrets = uses+", x", secrets+"  x: {from: env, path: FREE}\n"
	}
	return "name: s\nentries:\n" + entries + "  api: {uses: [" + uses + "]}\nsecrets:\n" + secrets + placedAlike([]string{"left", "api"})
}

var resultsByHand = []struct {
	name, text string
	want       []workedOut
}{
	{"one of the group", oneOrTwo(false, false, false), []workedOut{{"start", "d start", endsFree, noPlace, noPlace}}},
	// Only d gives X once start and d are made. The one that asks is none of them.
	{"one of the group and one that asks", oneOrTwo(false, true, false), []workedOut{{"start", "d start", endsFree, noPlace, [4]string{"api", "X", "a", "d"}}}},
	{"two of the group", oneOrTwo(true, false, false), []workedOut{
		{"start", "b d e start", endsContested, [4]string{"api", "X", "d", "e"}, noPlace},
		// b needs E of e alone, and d stands beside these two.
		{"b", "b e", endsFree, noPlace, [4]string{"api", "X", "d", "e"}},
	}},
	// X comes from d and e already, and the one that asks makes a pair of its own with either.
	// Of two that ask, the first in the order of the ids is told.
	{"two of the group and one that asks", oneOrTwo(true, true, false), []workedOut{
		{"start", "b d e start", endsContested, [4]string{"api", "X", "d", "e"}, [4]string{"api", "X", "a", "d"}},
		{"b", "b e", endsFree, noPlace, [4]string{"api", "X", "a", "e"}},
	}},
	{"one of the group and one that asks, the name is left", oneOrTwo(false, true, true), []workedOut{
		{"start", "d start x", endsFree, noPlace, [4]string{"api", "X", "a", "d"}},
		{"d", "d x", endsFree, noPlace, [4]string{"api", "X", "a", "d"}},
		{"a", "a x", endsFree, noPlace, [4]string{"api", "X", "d", "a"}},
	}},
	{"two of the group and one that asks, the name is left", oneOrTwo(true, true, true), []workedOut{
		{"start", "b d e start x", endsContested, [4]string{"api", "X", "d", "e"}, [4]string{"api", "X", "a", "d"}},
		{"b", "b e x", endsFree, noPlace, [4]string{"api", "X", "a", "e"}},
		{"d", "d x", endsFree, noPlace, [4]string{"api", "X", "a", "d"}},
		{"e", "e x", endsFree, noPlace, [4]string{"api", "X", "a", "e"}},
		{"a", "a x", endsFree, noPlace, [4]string{"api", "X", "d", "a"}},
	}},
	// d asks for B, and e for C. B comes first.
	{"two names that others ask for", `name: s
entries:
  api: {uses: [a, b, d, e]}
  cron: {uses: [a]}
secrets:
  a: {from: env, path: C}
  b: {from: env, name: C, path: B}
  c: {from: env, name: HELD}
  d: {from: env, name: HELD, path: B}
  e: {from: env, path: C}
targets: {dev: {runtime: docker-compose, entries: {api: container, cron: container}}}
`, []workedOut{
		{"a", "a b", endsFree, noPlace, [4]string{"api", "B", "d", "b"}},
		{"e", "b e", endsFree, noPlace, [4]string{"api", "B", "d", "b"}},
	}},
	{"the ids the other way round", `name: s
entries:
  left: {uses: [m, y]}
  right: {uses: [m, z]}
  tail: {uses: [z, c]}
  api: {uses: [y, c, zz]}
secrets:
  m: {from: env, path: HELD}
  y: {from: env, name: HELD, path: X}
  z: {from: env, name: HELD, path: E}
  c: {from: env, name: E, path: X}
  zz: {from: env, path: X}
targets: {dev: {runtime: docker-compose, entries: {left: container, api: container}}}
`, []workedOut{
		{"m", "c m y z", endsContested, [4]string{"api", "X", "c", "y"}, [4]string{"api", "X", "zz", "c"}},
		{"z", "c z", endsFree, noPlace, [4]string{"api", "X", "y", "c"}},
	}},
	{"two that take one name, and one that asks for another", strings.Replace(strings.Replace(oneOrTwo(true, false, false),
		"tail: {uses: [b, e]}", "tail: {uses: [b, e, q]}", 1), "secrets:\n", "secrets:\n  q: {from: env, path: E}\n", 1), []workedOut{
		{"start", "b d e start", endsContested, [4]string{"api", "X", "d", "e"}, [4]string{"tail", "E", "q", "b"}},
	}},
	{"a name that is kept behind one that two take, and one that asks", strings.Replace(strings.Replace(oneOrTwo(true, false, false),
		"tail: {uses: [b, e]}", "tail: {uses: [b, e, q, k]}", 1), "secrets:\n", "secrets:\n  q: {from: env, path: E}\n  k: {from: env, name: X}\n", 1), []workedOut{
		{"start", "b d e start", endsBlocked, [4]string{"tail", "X", "e", "k"}, [4]string{"tail", "E", "q", "b"}},
	}},
	// In cron a keeps B, so it does not help d that b leaves it there, and b is none of the group.
	{"a name that one keeps and another is to leave", `name: s
entries:
  api: {uses: [b, c]}
  cron: {uses: [a, b, c, d]}
secrets:
  a: {from: env, name: B, path: B}
  b: {from: env, path: D}
  c: {from: env, path: D}
  d: {from: env, path: B}
targets: {dev: {runtime: docker-compose, entries: {api: container, cron: container}}}
`, []workedOut{
		{"c", "c d", endsBlocked, [4]string{"cron", "B", "d", "a"}, [4]string{"api", "D", "b", "c"}},
		{"b", "b d", endsBlocked, [4]string{"cron", "B", "d", "a"}, [4]string{"api", "D", "c", "b"}},
	}},
	{"a ring and one that asks", "name: s\nentries: {api: {uses: [a, b, c]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: A}, c: {from: env, path: A}}\n" + apiPlaced, []workedOut{
		{"a", "a b", endsInRing, noPlace, [4]string{"api", "A", "c", "b"}},
		{"b", "a b", endsInRing, noPlace, [4]string{"api", "A", "c", "b"}},
		{"c", "a b c", endsContested, [4]string{"api", "A", "b", "c"}, noPlace},
	}},
	// Both branches lead to n, which leaves N for M. There f asks, and in web both branches take N.
	{"branches that meet in one", `name: s
entries:
  one: {uses: [start, l]}
  two: {uses: [start, r]}
  three: {uses: [l, n]}
  four: {uses: [r, n, f]}
  web: {uses: [l, r]}
secrets:
  start: {from: env, path: HELD}
  l: {from: env, name: HELD, path: N}
  r: {from: env, name: HELD, path: N}
  n: {from: env, path: M}
  f: {from: env, path: M}
targets: {dev: {runtime: docker-compose, entries: {one: container, web: container}}}
`, []workedOut{
		{"start", "l n r start", endsContested, [4]string{"web", "N", "l", "r"}, [4]string{"four", "M", "f", "n"}},
		{"l", "l n", endsFree, noPlace, [4]string{"four", "M", "f", "n"}},
	}},
	{"three that take one name", `name: s
entries:
  one: {uses: [start, c, p]}
  two: {uses: [start, d, q]}
  three: {uses: [start, b, o]}
  api: {uses: [o, p, q]}
secrets:
  start: {from: env, path: HELD}
  b: {from: env, name: HELD, path: O}
  c: {from: env, name: HELD, path: P}
  d: {from: env, name: HELD, path: Q}
  o: {from: env, path: X}
  p: {from: env, path: X}
  q: {from: env, path: X}
targets: {dev: {runtime: docker-compose, entries: {one: container, api: container}}}
`, []workedOut{{"start", "b c d o p q start", endsContested, [4]string{"api", "X", "o", "p"}, noPlace}}},
}

func writtenPair(at [4]string) pairAt {
	return pairAt{nameIn{at[0], at[1]}, secretOrigin(at[2]), secretOrigin(at[3])}
}

// TestDecisionResultByHand holds the verdict, the enumeration and the counts to what is written, and
// the hints with every limit to the enumeration.
func TestDecisionResultByHand(t *testing.T) {
	for _, c := range resultsByHand {
		t.Run(c.name, func(t *testing.T) {
			if formerPlan(c.text) == nil {
				t.Fatal("the old parser refuses the file")
			}
			s := checked(t, c.text)
			count, model := newRecount(t, s.tree), decideAll(t, s.tree)
			for _, w := range c.want {
				group := strings.Fields(w.group)
				r := count.resultOf(w.id)
				if !slices.Equal(r.group, group) || r.end != w.end || w.at != noPlace && r.at != writtenPair(w.at) || (r.beside != nil) != (w.beside != noPlace) || r.beside != nil && *r.beside != writtenPair(w.beside) {
					t.Errorf("%s: counted is %q, %d at %v, beside %v, and written %+v", w.id, r.group, r.end, r.at, r.beside, w)
				}
				if e := model[w.id]; !slices.Equal(e.group, group) || e.standing != modelTogether || (e.beside != nil) != (w.beside != noPlace) {
					t.Errorf("%s: the enumeration has %v of %q, beside %v, and written is %+v", w.id, e, e.group, e.beside, w)
				}
				v, n := namesHeld(told(t, s, pathOf(w.id)).verdict)
				if n != 1 || v.standing != needsTogether || v.chain == nil {
					t.Errorf("%s: no end is decided", w.id)
					continue
				}
				if v.chain.end != w.end {
					t.Errorf("%s: the end is %d, and written is %d", w.id, v.chain.end, w.end)
				} else if w.at != noPlace && pairOf(v.chain.at) != writtenPair(w.at) {
					t.Errorf("%s: the end is at %v, and written is %v", w.id, pairOf(v.chain.at), w.at)
				}
				switch b := besideOf(v.chain); {
				case b == nil && w.beside != noPlace:
					t.Errorf("%s: nothing is beside the group, and written is %v", w.id, w.beside)
				case b != nil && (w.beside == noPlace || pairOf(*b) != writtenPair(w.beside)):
					t.Errorf("%s: beside the group is %v, and written is %v", w.id, pairOf(*b), w.beside)
				}
			}
			h := newHeldNames()
			h.look(t, c.name, c.text)
			h.report(t)
		})
	}
}

// TestDecisionResultBesideWhatIsUnread: it is not known whether the group is enough, and a proposal
// that is beside it is told all the same.
func TestDecisionResultBesideWhatIsUnread(t *testing.T) {
	const text = `name: s
entries:
  api: {uses: [start, b, o]}
  web: {uses: [b, odd]}
resources: {odd: {type: cache, settings: 5}}
secrets:
  start: {from: env, path: HELD}
  b: {from: env, name: HELD, path: NEXT}
  o: {from: env, path: NEXT}
targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}
`
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses the file")
	}
	c := told(t, checked(t, text), pathOf("start"))
	v, n := namesHeld(c.verdict)
	if n != 1 || v.chain == nil || v.chain.end != endsUnknown {
		t.Fatalf("%d reasons, %+v", n, v)
	}
	if b := besideOf(v.chain); b == nil || pairOf(*b) != writtenPair([4]string{"api", "NEXT", "o", "b"}) {
		t.Errorf("beside the group is %+v", b)
	}
	plain, withheld := bothHintsOf(t, text, "start")
	e := modelled{beside: &modelConflict{"api", "NEXT", "o", []origin{secretOrigin("b")}}}
	for _, one := range []struct {
		hint   string
		hidden bool
	}{{plain, false}, {withheld, true}} {
		if wrong := besideWrong(one.hint, e, one.hidden); wrong != "" {
			t.Errorf("%s: %s", wrong, one.hint)
		}
		if strings.Contains(one.hint, toldIsNotEnough) || !strings.Contains(one.hint, toldIsNotKnown) {
			t.Errorf("what is not known is told in another way: %s", one.hint)
		}
	}
}
