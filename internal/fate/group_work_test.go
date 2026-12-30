package fate

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// sharedPair has two secrets that each leave one name, for which many others wait, and take
// one that another secret asks for as well, in many entries. The entries of the two come one
// after the other, or by turns.
func sharedPair(roots, entries int, byTurns bool) string {
	var w strings.Builder
	w.WriteString("name: s\nentries:\n")
	for _, side := range []string{"a", "b"} {
		w.WriteString("  side" + side + ": {uses: [" + side + repeatedly("", ", r#", roots) + "]}\n")
	}
	for i := range entries {
		n := decimal(10_000 + i)
		for _, side := range []string{"a", "b"} {
			name := "e" + side + n
			if byTurns {
				name = "e" + n + side
			}
			w.WriteString("  " + name + ": {uses: [" + side + ", x" + side + "]}\n")
		}
	}
	w.WriteString("secrets:\n  a: {from: env, name: MOVE, path: LEFT}\n  b: {from: env, name: MOVE, path: RIGHT}\n  xa: {from: env, path: LEFT}\n  xb: {from: env, path: RIGHT}\n")
	return w.String() + repeatedly("", "  r#: {from: env, path: MOVE}\n", roots) + dockerRuns("sidea", "sideb")
}

// aChain is a chain of secrets that each take the name of the next one, in entries of their
// own.
func aChain(n int) (entries, secrets string) {
	var e, s strings.Builder
	for i := range n {
		number := strings.NewReplacer("#", decimal(i), "N", decimal(i+1))
		e.WriteString(number.Replace("  l#: {uses: [c#, cN]}\n"))
		s.WriteString(number.Replace("  c#: {from: env, name: K#, path: KN}\n"))
	}
	last := strings.NewReplacer("#", decimal(n))
	return e.String(), s.String() + last.Replace("  c#: {from: env, name: K#, path: FREE}\n")
}

// sharedChain has many secrets that wait for the first one of a chain.
func sharedChain(n int) string {
	entries, secrets := aChain(n)
	return "name: s\nentries:\n" + repeatedly("", "  h#: {uses: [r#, c0]}\n", n) + entries + "secrets:\n" + repeatedly("", "  r#: {from: env, path: K0}\n", n) + secrets + dockerRuns("h0")
}

// manyForOneName has one name for which many secrets ask beside one of those that change
// together, and many secrets that wait for that one.
func manyForOneName(n int) string {
	return "name: s\nentries:\n  left: {uses: [d" + repeatedly("", ", r#", n) + "]}\n  api: {uses: [d" + repeatedly("", ", a#", n) + "]}\nsecrets:\n  d: {from: env, name: HELD, path: X}\n" +
		repeatedly("", "  r#: {from: env, path: HELD}\n  a#: {from: env, path: X}\n", n) + dockerRuns("left", "api")
}

// wagonsOnAChain has a wagon for each secret of a chain, which brings it to an entry where
// something has the name that it is to get.
func wagonsOnAChain(n int) string {
	entries, secrets := aChain(n)
	return "name: s\nentries:\n  api: {path: a, uses: [h0" + repeatedly("", ", k#", n) + "]}\n  first: {uses: [start, c0]}\n" + entries +
		"secrets:\n  start: {from: env, path: K0}\n  h0: {from: env, name: H}\n" + repeatedly("", "  k#: {from: env, name: K1#}\n", n) + secrets +
		repeatedly("seams:\n", "  S#: {impl: x, path: a, uses: [c#]}\n", n) + dockerRuns("api", "first")
}

// TestWorkOfGroupsGrowsWithTheFile: however many proposals lead to the same changes, and
// however many of these they share.
func TestWorkOfGroupsGrowsWithTheFile(t *testing.T) {
	for _, g := range someOf([]growing{
		{"a pair that all share, one after the other", 1000, func(n int) string { return sharedPair(n, n, false) }},
		{"a pair that all share, by turns", 1000, func(n int) string { return sharedPair(n, n, true) }},
		{"rungs, chain after chain", 240, func(n int) string { return rungs(n, false) }},
		{"rungs, level after level", 240, func(n int) string { return rungs(n, true) }},
		{"one chain for many", 700, sharedChain},
		{"one name for many", 1200, manyForOneName},
		{"wagons on a chain", 600, wagonsOnAChain},
		{"needs that take one another away", 480, layered},
		{"the same beside rings", 300, besideRings},
		{"rings that nothing leads to any more", 300, ringThatIsLeft},
	}) {
		t.Run(g.name, func(t *testing.T) { growsWithTheFile(t, g) })
	}
}

// Files in which each of many proposals leads to two changes are told what to do, whatever the
// entries are called, and one past the budget is still told that it is.
func TestGroupsFitIntoTheBudget(t *testing.T) {
	const n = 2200
	for _, byTurns := range []bool{false, true} {
		found := codes(unversionedOf(t, sharedPair(n, n, byTurns)))
		if found[diag.DefinitionTooLarge.String()] > 0 || found[diag.DefinitionFindingsCut.String()] != 1 || found[diag.FateRenamed.String()] < 90 {
			t.Errorf("by turns %t: %v", byTurns, found)
		}
	}
	long := strings.Replace(sharedPair(n, n, true), "name: s\n", "name: "+strings.Repeat("s", 10_000)+"\n", 1)
	if found := codes(unversionedOf(t, long)); len(found) != 2 || found[diag.DefinitionTooLarge.String()] != 1 || found[diag.DefinitionVersionMissing.String()] != 1 {
		t.Errorf("past the budget: %v", found)
	}
}

// pointersOf returns the pointers of the findings of a text that a file with a version is
// asked about.
func pointersOf(t *testing.T, text string) []string {
	t.Helper()
	var out []string
	for _, one := range checked(t, text).found {
		if one.row.answers() {
			out = append(out, one.exact())
		}
	}
	return out
}

// TestHintsOfWhatIsReturned: where it is known which findings are returned, their answers are
// worked out together, are the same in any order, and are all whole or all the rule.
func TestHintsOfWhatIsReturned(t *testing.T) {
	for name, text := range map[string]string{"crossed": crossed(3), "brought": broughtAndTaken, "rungs": rungs(3, true), "wagons": wagonsOnAChain(4)} {
		tree, pointers := read(t, text).Tree, pointersOf(t, text)
		answers := func(budget int, returned []string, order []string) (map[string]string, int) {
			h := HintsOf(tree, plainly)
			h.work = newWork(budget)
			h.Returned(returned)
			out := map[string]string{}
			for _, pointer := range slices.Concat(order, order) {
				hint, _ := h.Hint(pointer, true)
				if before, there := out[pointer]; there && before != hint {
					t.Errorf("%s, %s: %q, and then %q", name, pointer, before, hint)
				}
				out[pointer] = hint
			}
			return out, budget - h.work.left
		}
		reversed := slices.Clone(pointers)
		slices.Reverse(reversed)
		whole, needs := answers(maxWork, pointers, pointers)
		same := func(what string, got, want map[string]string) {
			for pointer := range want {
				if got[pointer] != want[pointer] {
					t.Errorf("%s, %s, %s: %q, want %q", name, what, pointer, got[pointer], want[pointer])
				}
			}
		}
		got, _ := answers(maxWork, pointers, reversed)
		same("reversed", got, whole)
		got, _ = answers(needs, pointers, pointers)
		same("with just enough", got, whole)
		rules := map[string]string{}
		changed := 0
		for _, pointer := range pointers {
			rules[pointer], _ = Hint(tree, pointer, false, plainly)
			if rules[pointer] != whole[pointer] {
				changed++
			}
		}
		// The work for the groups is the last. Without all of it none of them is settled, and all else is
		// said as with work to spare. What comes before it is needed for more than the rules.
		full := HintsOf(tree, plainly)
		full.Returned(pointers)
		full.Hint(pointers[0], true)
		inGroups, optional := map[string]bool{}, full.all.names.optional
		for of, c := range full.told {
			if slices.ContainsFunc(c.reasons, func(why reason) bool { return why.kind == nameHeld && why.names.needsGroup() }) {
				inGroups[of.pointer] = true
			}
		}
		if len(inGroups) == 0 || optional <= 0 || optional >= needs {
			t.Fatalf("%s: %d of %d steps are for groups, of %d findings", name, optional, needs, len(inGroups))
		}
		for _, order := range [][]string{pointers, reversed} {
			for _, budget := range []int{needs - 1, needs - optional} {
				got, _ = answers(budget, pointers, order)
				open := 0
				for _, pointer := range pointers {
					hint := got[pointer]
					if strings.Contains(hint, notSettled) {
						open++
					}
					if hint != whole[pointer] && !(inGroups[pointer] && strings.Contains(hint, notSettled)) || strings.Contains(hint, "have to be changed together") || strings.Contains(hint, "is not enough") {
						t.Errorf("%s, with %d of %d steps, %s: %q, and with all %q", name, budget, needs, pointer, hint, whole[pointer])
					}
				}
				if open == 0 {
					t.Errorf("%s, with %d of %d steps: nothing is said not to be settled", name, budget, needs)
				}
			}
			got, _ = answers(needs-optional-1, pointers, order)
			same("with one step less than all but the groups takes", got, rules)
		}
		alone := map[string]string{}
		for _, pointer := range pointers {
			alone[pointer], _ = Hint(tree, pointer, true, plainly)
		}
		for _, order := range [][]string{pointers, reversed} {
			got, _ = answers(maxWork, nil, order)
			same("without what is returned", got, alone)
			got, _ = answers(maxWork, pointers[:1], order)
			same("outside of what is returned", got, alone)
		}
		if changed == 0 || len(pointers) < 3 {
			t.Errorf("%s: %d of %d answers say more than the rule", name, changed, len(pointers))
		}
	}
}

// TestHintsAskedBeforeWhatIsReturned: what was asked before it was known what is returned leaves
// nothing behind, neither in the answers nor in the budget.
func TestHintsAskedBeforeWhatIsReturned(t *testing.T) {
	const bracket = "which another finding asks for"
	text := "name: s\nentries: {main: {path: m, uses: [start, mid]}, api: {path: a, uses: [other]}}\nsecrets: {start: {from: env, path: MID}, mid: {from: env, path: X}, other: {from: env, name: X}}\n" +
		"seams: {W: {impl: x, path: a, uses: [mid]}}\n" + dockerRuns("main", "api")
	tree, pointers := read(t, text).Tree, pointersOf(t, text)
	asked := func(budget int, early string) (map[string]string, int) {
		h := HintsOf(tree, plainly)
		h.work = newWork(budget)
		if early != "" {
			if hint, _ := h.Hint(early, true); strings.Contains(hint, bracket) {
				t.Errorf("%s alone: %s", early, hint)
			}
		}
		h.Returned(pointers)
		out := map[string]string{}
		for _, pointer := range pointers {
			out[pointer], _ = h.Hint(pointer, true)
		}
		return out, budget - h.work.left
	}
	fresh, needs := asked(maxWork, "")
	if !slices.ContainsFunc(pointers, func(pointer string) bool { return strings.Contains(fresh[pointer], bracket) }) {
		t.Error("no answer says that another finding asks for a change")
	}
	for _, early := range pointers {
		for _, budget := range []int{maxWork, needs, needs - 1} {
			want, steps := asked(budget, "")
			got, took := asked(budget, early)
			if !maps.Equal(got, want) {
				t.Errorf("%s first, with %d steps: %q, want %q", early, budget, got, want)
			}
			if took != steps {
				t.Errorf("%s first, with %d steps: %d are used, and %d without that", early, budget, took, steps)
			}
		}
	}
}

// ringOf has secrets that each take the name of the next one, and the last one that of the
// first.
func ringOf(n int) string {
	entries, secrets := aChain(n)
	return "name: s\nentries:\n" + entries + "  back: {uses: [c0, c" + decimal(n) + "]}\nsecrets:\n" + strings.Replace(secrets, "FREE", "K0", 1) + dockerRuns("back")
}

// layered has a wagon that brings many secrets to one entry, where each needs another one to leave
// its name. That leads to a new name for the next secret, which then needs nothing, and so on: each
// step of the group settles a little more.
func layered(n int) string {
	var e, x strings.Builder
	brought, holds := []string{}, []string{}
	for i := range n {
		r := strings.NewReplacer("#", decimal(i), "N", decimal(i+1))
		e.WriteString(r.Replace("  l#: {uses: [w#, u#]}\n  m#: {uses: [u#, sN]}\n"))
		x.WriteString(r.Replace("  s#: {from: env, name: X#, path: F#}\n  w#: {from: env, name: X#, path: Z#}\n  u#: {from: env, name: Z#, path: XN}\n"))
		brought, holds = append(brought, "s"+decimal(i)), append(holds, "w"+decimal(i))
	}
	x.WriteString("  s" + decimal(n) + ": {from: env, name: X" + decimal(n) + "}\n")
	return "name: s\nseams: {W: {impl: x, path: a, uses: [" + strings.Join(brought, ", ") + "]}}\nentries:\n  api: {path: a, uses: [" + strings.Join(holds, ", ") + "]}\n" + e.String() + "secrets:\n" + x.String() + dockerRuns("api", "l0")
}

// besideRings has the same beside two secrets that change their names with one another, and as
// many more of these pairs, each of which needs the next one.
func besideRings(n int) string {
	var entries, secrets strings.Builder
	for i := range n {
		r := strings.NewReplacer("#", decimal(i), "N", decimal(i+1))
		entries.WriteString(r.Replace("  r#: {uses: [p#, q#, pN]}\n"))
		secrets.WriteString(r.Replace("  p#: {from: env, name: P#, path: Q#}\n  q#: {from: env, name: Q#, path: P#}\n"))
	}
	secrets.WriteString("  p" + decimal(n) + ": {from: env, name: REST}\n")
	text := strings.Replace(layered(n), "entries:\n", "entries:\n"+entries.String(), 1)
	return strings.Replace(text, "secrets:\n", "secrets:\n"+secrets.String(), 1)
}

// ringThatIsLeft has layers of which each leads to a ring as well. Where a layer turns out not to
// be needed, nothing leads to its ring any more, but the two in it still lead to one another.
func ringThatIsLeft(n int) string {
	var entries, secrets strings.Builder
	for i := range n {
		r := strings.NewReplacer("#", decimal(i))
		entries.WriteString(r.Replace("  k#: {uses: [w#, p#, q#]}\n"))
		secrets.WriteString(r.Replace("  p#: {from: env, name: Z#, path: Q#}\n  q#: {from: env, name: Q#, path: Z#}\n"))
	}
	text := strings.Replace(layered(n), "entries:\n", "entries:\n"+entries.String(), 1)
	return strings.Replace(text, "secrets:\n", "secrets:\n"+secrets.String(), 1)
}

// stillBrought has a wagon that brings x1 with the name B, and x2. In its group x1 gets another
// name and x2 gets B, so the entry api still gets B by the wagon.
var stillBrought = `name: s
seams: {W: {impl: x, path: a, uses: [x1, x2, x3]}}
entries:
  api: {path: a, uses: [y, g]}
  m: {uses: [g, x2]}
  n: {uses: [x2, x1]}
secrets:
  x1: {from: env, name: B, path: C}
  x2: {from: env, name: A, path: B}
  x3: {from: env, name: G, path: H}
  y: {from: env, name: B, path: F}
  g: {from: env, name: G, path: A}
` + dockerRuns("api", "m", "n")

// broughtAlready has a wagon that brings a queue which the entry has by a trigger, where a secret
// that leaves has the name of its address. Another secret asks for that name as well.
var broughtAlready = `name: s
resources: {q: {type: queue}}
seams: {W: {impl: x, path: a, uses: [q, t]}}
entries: {api: {path: a, triggers: [{queue: {from: q}}], uses: [s, u, o]}}
secrets:
  s: {from: env, name: QUEUE_URL, path: K}
  t: {from: env, name: U}
  u: {from: env, name: U, path: V}
  o: {from: env, name: O, path: QUEUE_URL}
` + dockerRuns("api")
