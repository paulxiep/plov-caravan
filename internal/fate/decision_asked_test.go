package fate

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

const wordsOfAsked = ", which another finding asks for"

// brings is a file with a group whose m gets a name in api that n has, once a wagon has brought n there.
// Beside it can stand things that have no part in anything, before the group and after it.
func brings(before, after int) string {
	filler := func(name string, n int) string {
		return repeatedly("", "  "+name+"#: {from: env, path: FILLED_"+name+"#}\n", n)
	}
	return "name: s\nentries: {api: {path: a, uses: [m]}, left: {uses: [start, m]}}\nsecrets:\n" + filler("before", before) +
		"  start: {from: env, path: HELD}\n  m: {from: env, name: HELD, path: N}\n  n: {from: env}\n" + filler("after", after) +
		"seams: {W: {impl: x, path: a, uses: [n]}}\n" + placedAPI
}

func hintIn(t *testing.T, found diag.Diagnostics, pointer string) string {
	t.Helper()
	i := slices.IndexFunc(found, func(d diag.Diagnostic) bool { return d.Pointer == pointer })
	if i < 0 {
		t.Fatalf("no finding at %s", pointer)
	}
	return found[i].Hint
}

// TestDecisionAskedOrNot: that another finding asks for what is beside a group is said where that
// finding is in the answer, and only there.
func TestDecisionAskedOrNot(t *testing.T) {
	const clause = `, and if the secret "n" is added to "uses" of the entry "api" as well`
	if formerPlan(brings(0, 3)) == nil {
		t.Fatal("the old parser refuses it")
	}
	seen := map[string][]bool{}
	for _, after := range []int{0, 20, 92, 93, 94, 95, 96, 97, 98, 400} {
		text := brings(0, after)
		found, all := unversionedOf(t, text), checkOf(t, text)
		asks := newLoaderAsks(t, text)
		for _, c := range []struct {
			name, hint, clause string
			asked              bool
		}{
			{"without a version", hintIn(t, found, "/secrets/start/path"), clause, slices.ContainsFunc(found, func(d diag.Diagnostic) bool { return d.Pointer == "/seams/W/uses" })},
			{"without a cut", hintIn(t, all, "/secrets/start/path"), clause, true},
			{"with a version", asks.answers(t)["/secrets/start/path"], `, and if a secret is added to "uses" of an entry as well`, slices.Contains(asks.pointers, "/seams/W/uses")},
		} {
			seen[c.name] = append(seen[c.name], c.asked)
			want := c.clause + ", "
			if c.asked {
				want = c.clause + wordsOfAsked + ", "
			}
			if !strings.Contains(c.hint, want) {
				t.Errorf("%d more, %s, and the wagon is among those returned: %t: %s", after, c.name, c.asked, c.hint)
			}
		}
	}
	t.Logf("the wagon is among those returned: %v", seen)
	for _, name := range []string{"without a version", "with a version"} {
		if n := len(seen[name]); !seen[name][0] || seen[name][n-1] {
			t.Errorf("%s: %v", name, seen[name])
		}
	}
}

// TestDecisionAskedInEveryFile holds the words to the offers of files with wagons.
func TestDecisionAskedInEveryFile(t *testing.T) {
	r, faults := rand.New(rand.NewSource(105)), wrongs{}
	besides, asked := 0, 0
	for range filesOfDecisions / 2 {
		text := wagonFile(r)
		if formerPlan(text) == nil {
			continue
		}
		s := checked(t, text)
		hand := changesByHand(t, s)
		for i, c := range hand.changes {
			if as, via := hand.stands(i); as != needsTogether || via {
				continue
			}
			o := hand.outcome(i)
			want := o.beside != nil && hand.shows(s, o.beside.change)
			if o.beside != nil {
				besides++
			}
			if want {
				asked++
			}
			hint := told(t, s, c.finding).hint()
			if has := besideStarts.FindStringSubmatch(hint); (has != nil) != (o.beside != nil) || has != nil && (has[3] != "") != want {
				faults.add(text+"\n# "+c.finding+": "+hint, "what is beside a group, and whether another finding asks for it (%t, %t)", o.beside != nil, want)
			}
		}
	}
	t.Logf("%d groups with one change beside them, which another finding asks for in %d", besides, asked)
	faults.report(t)
	if filesOfDecisions > 1000 && asked == 0 {
		t.Error("too few to show anything")
	}
}

// TestDecisionAskedByOneOfSeveral: two wagons would bring the same thing to the same entry. That another
// finding asks for it is said where one of the two is shown, whichever comes first.
func TestDecisionAskedByOneOfSeveral(t *testing.T) {
	const file = `name: s
entries: {api: {path: a, uses: [m, k]}, left: {uses: [start, m]}}
secrets:
  start: {from: env, path: HELD}
  m: {from: env, name: HELD, path: N}
  n: {from: env}
  k: {from: env, name: KEPT}
  x: {from: env, name: KEPT}
seams:
  V: {impl: x, path: a, uses: [FIRST]}
  W: {impl: x, path: a, uses: [SECOND]}
` + placedAPI
	for _, c := range []struct {
		name, first, second string
		shown               [2]bool
	}{
		{"the later one is shown", "n, x", "n", [2]bool{false, true}},
		{"the earlier one is shown", "n", "n, x", [2]bool{true, false}},
		{"both are shown", "n", "n", [2]bool{true, true}},
		{"neither is shown", "n, x", "n, x", [2]bool{false, false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := strings.NewReplacer("FIRST", c.first, "SECOND", c.second).Replace(file)
			if formerPlan(text) == nil {
				t.Fatal("the old parser refuses it")
			}
			s := checked(t, text)
			at := [2]int{}
			for i, wagon := range []string{"V", "W"} {
				at[i] = slices.IndexFunc(s.found, func(f finding) bool { return label(f) == "wagon-uses dropped /seams/"+wagon+"/uses" })
				if shown := len(s.told[at[i]].offers) > 0; shown != c.shown[i] {
					t.Fatalf("the offer of %s is shown: %t", wagon, shown)
				}
			}
			if at[0] > at[1] {
				t.Fatal("the finding of V is the later one")
			}
			words := ` as well`
			if c.shown[0] || c.shown[1] {
				words += wordsOfAsked
			}
			for name, one := range map[string][2]string{
				"without a version": {hintIn(t, unversionedOf(t, text), "/secrets/start/path"), `, and if the secret "n" is added to "uses" of the entry "api"`},
				"without a cut":     {hintIn(t, checkOf(t, text), "/secrets/start/path"), `, and if the secret "n" is added to "uses" of the entry "api"`},
				"with a version":    {newLoaderAsks(t, text).answers(t)["/secrets/start/path"], `, and if a secret is added to "uses" of an entry`},
			} {
				if !strings.Contains(one[0], one[1]+words+", ") {
					t.Errorf("%s: %s", name, one[0])
				}
			}
			h := newHeldOutcomes()
			h.look(t, noRandom(), text, func(*handFile) string { return c.name })
			h.report(t)
			if n := h.way(c.name); n.beside == 0 || (n.asked > 0) != (c.shown[0] || c.shown[1]) {
				t.Errorf("counted are %d beside a group and %d asked for", n.beside, n.asked)
			}
		})
	}
}
