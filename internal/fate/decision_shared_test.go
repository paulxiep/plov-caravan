package fate

import (
	"fmt"
	"strings"
	"testing"
)

// In the files here much of what changes together is shared: long chains, names that many entries
// get, and parts that are reached by many ways. The work is to grow as the file does.

// weave is a file that is written one part after another.
type weave struct{ entries, secrets strings.Builder }

func (w *weave) entry(id string, uses ...string) {
	fmt.Fprintf(&w.entries, "  %s: {uses: [%s]}\n", id, strings.Join(uses, ", "))
}

// secret writes a secret. Without a name it has the one of its id, and without a path it stays.
func (w *weave) secret(id, name, path string) {
	fmt.Fprintf(&w.secrets, "  %s: {from: env", id)
	if name != "" {
		fmt.Fprintf(&w.secrets, ", name: %s", name)
	}
	if path != "" {
		fmt.Fprintf(&w.secrets, ", path: %s", path)
	}
	w.secrets.WriteString("}\n")
}

func (w *weave) text(placed ...string) string {
	return "name: s\nentries:\n" + w.entries.String() + "secrets:\n" + w.secrets.String() + placedAlike(placed)
}

// twoChainsToOneName has two chains of n secrets, of which no one waits for one of the other chain.
// The last two are to get one name, which x leaves, in each of m entries.
func twoChainsToOneName(n, m int) string {
	var w weave
	w.secret("x", "", "FREE")
	for _, side := range []string{"a", "b"} {
		var chain []string
		for i := range n {
			id, next := fmt.Sprintf("%s%d", side, i), fmt.Sprintf("%s%d", strings.ToUpper(side), i+1)
			if i == n-1 {
				next = "X"
			}
			w.secret(id, "", next)
			chain = append(chain, id)
		}
		w.entry(side+"entry", chain...)
	}
	for i := range m {
		w.entry(fmt.Sprintf("e%d", i), fmt.Sprintf("a%d", n-1), fmt.Sprintf("b%d", n-1), "x")
	}
	return w.text("aentry", "bentry")
}

// twoSidesOfALadder has two chains whose secrets of one level are to get one name in an entry of
// that level, where an owner of its own leaves it. A joined ladder has a secret that waits for both.
func twoSidesOfALadder(n int, joined bool) string {
	var w weave
	var first []string
	if joined {
		first = []string{"start"}
		w.secret("start", "", "K0")
	}
	for _, side := range []string{"a", "b"} {
		chain := first[:len(first):len(first)]
		for i := range n {
			id := fmt.Sprintf("%s%d", side, i)
			w.secret(id, fmt.Sprintf("K%d", i), fmt.Sprintf("K%d", i+1))
			chain = append(chain, id)
		}
		w.entry(side+"entry", chain...)
	}
	for i := range n {
		w.entry(fmt.Sprintf("e%d", i), fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i), fmt.Sprintf("x%d", i))
		w.secret(fmt.Sprintf("x%d", i), fmt.Sprintf("K%d", i+1), fmt.Sprintf("FREE%d", i))
	}
	return w.text("aentry", "bentry")
}

// chainOfDiamonds has a secret at each level that waits for two, which both wait for the one of the
// next level. So the last is reached in as many ways as there are choices. With "asked" another
// secret asks for a name of each level, and with "both" the two of a level take it in one entry.
func chainOfDiamonds(n int, asked, both bool) string {
	var w weave
	for i := range n {
		top, l, r, next, name := fmt.Sprintf("d%d", i), fmt.Sprintf("l%d", i), fmt.Sprintf("r%d", i), fmt.Sprintf("d%d", i+1), fmt.Sprintf("D%d", i+1)
		w.secret(top, "", fmt.Sprintf("H%d", i))
		w.secret(l, fmt.Sprintf("H%d", i), name)
		w.secret(r, fmt.Sprintf("H%d", i), name)
		left := []string{top, l, next}
		if asked {
			left = append(left, fmt.Sprintf("o%d", i))
			w.secret(fmt.Sprintf("o%d", i), "", name)
		}
		w.entry(fmt.Sprintf("le%d", i), left...)
		w.entry(fmt.Sprintf("re%d", i), top, r, next)
		if both {
			w.entry(fmt.Sprintf("both%d", i), l, r)
		}
	}
	w.secret(fmt.Sprintf("d%d", n), "", "FREE")
	return w.text("le0")
}

// askedAlongAChain is one chain of n secrets, and for the next name of each another secret asks in
// an entry of the two.
func askedAlongAChain(n int) string {
	var w weave
	var chain []string
	for i := range n {
		id := fmt.Sprintf("k%d", i)
		chain = append(chain, id)
		w.secret(id, "", fmt.Sprintf("K%d", i+1))
		w.secret(fmt.Sprintf("o%d", i), "", fmt.Sprintf("K%d", i+1))
		w.entry(fmt.Sprintf("e%d", i), id, fmt.Sprintf("o%d", i))
	}
	w.entry("all", chain...)
	return w.text("all")
}

// manyNamesBehindAChain is one chain of n secrets. The last waits for m secrets that each are to get a name
// of their own, for which another secret asks.
func manyNamesBehindAChain(n, m int) string {
	var w weave
	var chain []string
	for i := range n {
		id, next := fmt.Sprintf("k%d", i), fmt.Sprintf("K%d", i+1)
		if i == n-1 {
			next = "HELD"
		}
		chain = append(chain, id)
		w.secret(id, "", next)
	}
	w.entry("all", chain...)
	for i := range m {
		w.secret(fmt.Sprintf("m%d", i), "HELD", fmt.Sprintf("N%d", i))
		w.secret(fmt.Sprintf("o%d", i), "", fmt.Sprintf("N%d", i))
		w.entry(fmt.Sprintf("e%d", i), chain[n-1], fmt.Sprintf("m%d", i), fmt.Sprintf("o%d", i))
	}
	return w.text("all")
}

// sharedFiles vary the length of the chains, the entries that get a name and the number of names
// that several ask for, each apart and together.
var sharedFiles = []growing{
	{"two chains to one name, and its entries", 800, func(n int) string { return twoChainsToOneName(n, n) }},
	{"two chains to one name of 600 entries", 1000, func(n int) string { return twoChainsToOneName(n, 600) }},
	{"entries that get one name at the end of two chains of 600", 1300, func(n int) string { return twoChainsToOneName(600, n) }},
	{"a ladder of two sides", 500, func(n int) string { return twoSidesOfALadder(n, false) }},
	{"diamonds one behind another", 400, func(n int) string { return chainOfDiamonds(n, false, false) }},
	{"diamonds whose names are asked for", 350, func(n int) string { return chainOfDiamonds(n, true, false) }},
	{"diamonds whose two sides take one name", 350, func(n int) string { return chainOfDiamonds(n, false, true) }},
	{"a ladder of two sides that one waits for", 500, func(n int) string { return twoSidesOfALadder(n, true) }},
	{"a chain whose names are each asked for", 900, askedAlongAChain},
	{"a chain and the names behind it", 600, func(n int) string { return manyNamesBehindAChain(n, n) }},
	{"a chain before 500 names", 1000, func(n int) string { return manyNamesBehindAChain(n, 500) }},
	{"names behind a chain of 600", 700, func(n int) string { return manyNamesBehindAChain(600, n) }},
}

// TestDecisionWorkOfSharedParts: what is shared is not gone through again for each name, entry or
// way that leads to it.
func TestDecisionWorkOfSharedParts(t *testing.T) {
	for _, g := range someOf(sharedFiles) {
		t.Run(g.name, func(t *testing.T) { growsWithTheFile(t, g) })
	}
}

// TestDecisionRecountOfSharedParts holds small files of these kinds to the counts and to the enumeration.
func TestDecisionRecountOfSharedParts(t *testing.T) {
	var h recounts
	held := newHeldNames()
	for n := 1; n <= 4; n++ {
		for m := 1; m <= 3; m++ {
			for _, text := range []string{twoChainsToOneName(n, m), manyNamesBehindAChain(n, m)} {
				h.look(t, text)
				held.look(t, "shared", text)
			}
		}
		for _, text := range []string{
			twoSidesOfALadder(n, false), twoSidesOfALadder(n, true), askedAlongAChain(n),
			chainOfDiamonds(n, false, false), chainOfDiamonds(n, true, false), chainOfDiamonds(n, false, true), chainOfDiamonds(n, true, true),
		} {
			if formerPlan(text) == nil {
				t.Errorf("the old parser refuses\n%s", text)
			}
			h.look(t, text)
			held.look(t, "shared", text)
		}
	}
	h.report(t)
	held.report(t)
	if h.clean.groups+h.twice.groups < 100 {
		t.Error("too few to show anything")
	}
}

// TestDecisionWorkOfALongText: a look costs in proportion to the longest text of a file. With one of
// 200,000 letters it costs 12,497 steps, so a budget of 10,000,000 has 800 looks, and a file with
// 2,400 secrets is over it whatever is looked at in which way. The same file without the long text
// is not.
func TestDecisionWorkOfALongText(t *testing.T) {
	text := twoChainsToOneName(1200, 1)
	if c := costOf(t, text); tooLarge(c.found) {
		t.Errorf("the file without the long text takes too much, %d steps", c.steps)
	}
	long := strings.Replace(text, "entries:\n", "entries:\n  long: {path: "+strings.Repeat("a", 200_000)+"}\n", 1)
	if unit := stepsOf(200_000); maxWork/unit > 1200 {
		t.Fatalf("a look costs %d steps, and the budget has one for every other secret", unit)
	}
	for range timesOver {
		if c := costOf(t, long); !isTheOverrun(c.found) {
			t.Fatalf("%d steps, found %v", c.steps, codes(c.found))
		}
	}
}
