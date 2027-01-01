package fate

import (
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
)

func noRandom() *rand.Rand { return rand.New(rand.NewSource(1)) }

// sharedPairFile has two secrets that leave one name for two others, in each of many entries, and roots
// that wait for both. The entries of the two come one after another, or by turns.
func sharedPairFile(roots, entries int, alternate bool) string {
	var w strings.Builder
	w.WriteString("name: s\nentries:\n")
	for _, side := range []string{"a", "b"} {
		w.WriteString(repeatedly("  side"+side+": {uses: ["+side, ", r#", roots) + "]}\n")
	}
	for i := range entries {
		for _, side := range []string{"a", "b"} {
			name := fmt.Sprintf("e%s%04d", side, i)
			if alternate {
				name = fmt.Sprintf("e%04d%s", i, side)
			}
			fmt.Fprintf(&w, "  %s: {uses: [%s, x%s]}\n", name, side, side)
		}
	}
	w.WriteString("secrets:\n  a: {from: env, name: MOVE, path: LEFT}\n  b: {from: env, name: MOVE, path: RIGHT}\n  xa: {from: env, path: LEFT}\n  xb: {from: env, path: RIGHT}\n")
	return w.String() + repeatedly("", "  r#: {from: env, path: MOVE}\n", roots) + "targets: {dev: {runtime: docker-compose, entries: {sidea: container, sideb: container}}}\n"
}

// overlappingSuffixes has two chains of n secrets and a root for each level that waits for both of it, so
// that the groups are the ends of the same chains. For each name another secret asks.
func overlappingSuffixes(n int) string {
	asks := ""
	for i := range n {
		asks += fmt.Sprintf("  r%d: {from: env, path: K%d}\n  o%d: {from: env, path: K%d}\n", i, i, i, i+1)
	}
	return repeatedly("name: s\nentries:\n  alla: {uses: "+items("a#", n)+"}\n  allb: {uses: "+items("b#", n)+"}\n",
		"  ra#: {uses: [r#, a#]}\n  rb#: {uses: [r#, b#]}\n  oa#: {uses: [a#, o#]}\n", n) +
		"secrets:\n" + chainSecrets("a", n) + chainSecrets("b", n) + asks + "targets: {dev: {runtime: docker-compose, entries: {alla: container}}}\n"
}

func chainSecrets(id string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "  %s%d: {from: env, name: K%d, path: K%d}\n", id, i, i, i+1)
	}
	return b.String()
}

// manyRootsOnAChain has n roots that wait for the first of one chain of n.
func manyRootsOnAChain(n int) string {
	return repeatedly("name: s\nentries:\n  all: {uses: "+items("k#", n)+"}\n", "  e#: {uses: [r#, k0]}\n", n) +
		"secrets:\n" + chainSecrets("k", n) + repeatedly("", "  r#: {from: env, path: K0}\n", n) + "targets: {dev: {runtime: docker-compose, entries: {all: container}}}\n"
}

// manyProposalsAtOneName has n secrets that are to get one name in one entry, behind n roots.
func manyProposalsAtOneName(n int) string {
	return repeatedly("name: s\nentries:\n  api: {uses: "+items("m#", n)+"}\n", "  e#: {uses: [r#, m#]}\n", n) +
		repeatedly("secrets:\n", "  m#: {from: env, name: H#, path: N}\n  r#: {from: env, path: H#}\n", n) + placedAPI
}

// manyOutsideAtOneName has n roots that wait for one secret, and n others that ask for the name it gets.
func manyOutsideAtOneName(n int) string {
	return repeatedly("name: s\nentries:\n  api: {uses: [m, "+strings.TrimPrefix(items("o#", n), "[")+"}\n", "  e#: {uses: [r#, m]}\n", n) +
		repeatedly("secrets:\n  m: {from: env, name: HELD, path: N}\n", "  o#: {from: env, path: N}\n  r#: {from: env, path: HELD}\n", n) + placedAPI
}

// wagonsBehindAChain has n wagons that each bring s and t to an entry of their own. What t leads to is a
// chain of n that gives s another name, so that v, which has the name of s there, can stay.
func wagonsBehindAChain(n int) string {
	return repeatedly("name: s\nentries:\n  all: {uses: [h, "+strings.TrimPrefix(items("k#", n), "[")+"}\n  tail: {uses: [k"+decimal(n-1)+", s]}\n", "  e#: {path: p#, uses: [v, h]}\n", n) +
		"secrets:\n  v: {from: env, name: K" + decimal(n) + ", path: OTHER}\n  s: {from: env, name: K" + decimal(n) + ", path: FREE}\n  h: {from: env, name: Y, path: K0}\n  t: {from: env, name: Y}\n" +
		chainSecrets("k", n) + repeatedly("seams:\n", "  W#: {impl: x, path: p#, uses: [s, t]}\n", n) + "targets: {dev: {runtime: docker-compose, entries: {all: container}}}\n"
}

var filesOfGroups = []growing{
	{"two that leave one name for many entries", 1000, func(n int) string { return sharedPairFile(n, n, false) }},
	{"the same with the entries by turns", 1000, func(n int) string { return sharedPairFile(n, n, true) }},
	{"groups that are the ends of the same chains", 270, overlappingSuffixes},
	{"many roots of one chain", 900, manyRootsOnAChain},
	{"many proposals at one name", 850, manyProposalsAtOneName},
	{"many other changes at one name", 850, manyOutsideAtOneName},
	{"wagons that a chain takes a reason from", 700, wagonsBehindAChain},
}

// TestDecisionWorkOfGroups: what groups share is gone through once for all of them.
func TestDecisionWorkOfGroups(t *testing.T) {
	for _, g := range someOf(filesOfGroups) {
		t.Run(g.name, func(t *testing.T) {
			growsWithTheFile(t, g)
			if steps, answers := answersOf(t, g.text(g.n), maxWork, 2); len(steps) != 1 || len(answers) != 1 {
				t.Errorf("one file takes %v steps and gets %d answers", steps, len(answers))
			}
		})
		t.Run(g.name+", with a version", func(t *testing.T) {
			type taken struct {
				steps int
				bytes uint64
			}
			ask := func(n int) (out taken) {
				asks := newLoaderAsks(t, g.text(n))
				h := asks.hints(maxWork)
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				hints := answersIn(h, asks.pointers)
				runtime.ReadMemStats(&after)
				rule, _ := h.Hint(asks.pointers[0], false)
				if out = (taken{maxWork - leftOf(h), after.TotalAlloc - before.TotalAlloc}); hints[asks.pointers[0]] == rule {
					t.Errorf("at %d the hints are the rules alone, after %d steps", n, out.steps)
				}
				return out
			}
			one, again, two := ask(g.n), ask(g.n), ask(2*g.n)
			t.Logf("%d and twice that: %d and %d steps, %.2f times; %d and %d KB, %.2f times", g.n, one.steps, two.steps, float64(two.steps)/float64(one.steps), one.bytes>>10, two.bytes>>10, float64(two.bytes)/float64(one.bytes))
			if one.steps != again.steps {
				t.Errorf("one file takes %d steps and %d", one.steps, again.steps)
			}
			if float64(two.steps) > 2.5*float64(one.steps) || float64(two.bytes) > 2.7*float64(one.bytes) {
				t.Errorf("%d steps and %d bytes, and %d and %d for twice the file", one.steps, one.bytes, two.steps, two.bytes)
			}
		})
	}
}

// TestDecisionGroupsOfTheGrowingFiles holds small ones of these files to the editor and the count.
func TestDecisionGroupsOfTheGrowingFiles(t *testing.T) {
	for _, g := range filesOfGroups {
		t.Run(g.name, func(t *testing.T) {
			h := newHeldOutcomes()
			for n := 1; n <= 4; n++ {
				if formerPlan(g.text(n)) == nil {
					t.Fatalf("the old parser refuses\n%s", g.text(n))
				}
				h.look(t, noRandom(), g.text(n), func(*handFile) string { return "small" })
			}
			h.report(t)
			if h.way("small").groups == 0 {
				t.Error("no groups")
			}
		})
	}
}

// TestDecisionWorkOfLargeFiles: the two files that took too much once get their findings.
func TestDecisionWorkOfLargeFiles(t *testing.T) {
	type large struct {
		name, text string
		size       int
	}
	for _, c := range someOf([]large{
		{"entries by turns", sharedPairFile(2200, 2200, true), 214_771},
		{"entries one after another", sharedPairFile(2200, 2200, false), 214_771},
		{"two chains", twoChainsToOneName(1200, 1200), 0},
	}) {
		cost := costOf(t, c.text)
		t.Logf("%s: %d bytes, %d steps, %d KB", c.name, len(c.text), cost.steps, cost.bytes>>10)
		if tooLarge(cost.found) || len(cost.found) != 100 || c.size > 0 && len(c.text) != c.size {
			t.Errorf("%s: %d bytes, %d findings, %v", c.name, len(c.text), len(cost.found), codes(cost.found))
		}
		asks := newLoaderAsks(t, c.text)
		if hint := asks.answers(t)["/secrets/r0/path"]; c.size > 0 && !strings.Contains(hint, inOneGo) {
			t.Errorf("%s, with a version: %s", c.name, hint)
		}
	}
}
