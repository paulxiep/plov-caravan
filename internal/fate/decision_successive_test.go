package fate

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// In the files here a finding leads to one change after another, each of which decides whether the
// next is needed, and all of them have a part in something large. How many follow one another and
// how large that is grow apart and together.

// decText writes such a file. With turned the ids go down where they went up, in as many letters.
type decText struct {
	entries, secrets, seams strings.Builder
	turned                  bool
}

func (d *decText) id(kind string, i int) string {
	if d.turned {
		i = 9999 - i
	}
	return fmt.Sprintf("%s%04d", kind, i)
}

func (d *decText) entry(id string, uses ...string) {
	fmt.Fprintf(&d.entries, "  %s: {uses: [%s]}\n", id, strings.Join(uses, ", "))
}

func (d *decText) secret(id, name, path string) {
	if path != "" {
		path = ", path: " + path
	}
	fmt.Fprintf(&d.secrets, "  %s: {from: env, name: %s%s}\n", id, name, path)
}

func (d *decText) wagon(id, to string, uses ...string) {
	fmt.Fprintf(&d.seams, "  %s: {impl: x, provider: %s, uses: [%s]}\n", id, to, strings.Join(uses, ", "))
}

func (d *decText) text(placed string) string {
	return "name: s\nseams:\n" + d.seams.String() + "entries:\n" + d.entries.String() + "secrets:\n" + d.secrets.String() + placedAlike([]string{placed})
}

// minds writes n changes that follow one another. The wagon W brings s0 and on, and each w that has
// the name of one is to move, unless that one has moved. With w moves u, and with u the next s: so
// every other w stays. The name that w gets is the one of its u.
func (d *decText) minds(n int, nameOf func(int) string) (movers []string) {
	var brought []string
	for i := range n {
		s, w, u, next := d.id("s", i), d.id("w", i), d.id("u", i), d.id("s", i+1)
		d.entry(d.id("l", i), w, u)
		d.entry(d.id("m", i), u, next)
		d.secret(s, fmt.Sprintf("X%d", i), fmt.Sprintf("F%d", i))
		d.secret(w, fmt.Sprintf("X%d", i), nameOf(i))
		d.secret(u, nameOf(i), fmt.Sprintf("X%d", i+1))
		brought, movers = append(brought, s), append(movers, w)
	}
	d.secret(d.id("s", n), fmt.Sprintf("X%d", n), "")
	d.entry("api", movers...)
	d.wagon("W", "api", brought...)
	return movers
}

func decNumbered(name string) func(int) string {
	return func(i int) string { return name + decimal(i) }
}

// decWaysInto has a ring of k secrets, and some of the w lead into it.
func decWaysInto(n, k int, turned bool, into func(int) bool, closed bool) string {
	d := decText{turned: turned}
	d.minds(n, decNumbered("Z"))
	for i := range k {
		p, next := d.id("p", i), d.id("p", (i+1)%k)
		if i < n && into(i) {
			d.entry(d.id("j", i), d.id("w", i), p)
		}
		d.secret(p, fmt.Sprintf("Z%d", i), fmt.Sprintf("Z%d", (i+1)%k))
		if i == k-1 && !closed {
			d.entry("back", next)
			d.wagon("V", "back", p)
			continue
		}
		d.entry(d.id("k", i), p, next)
	}
	return d.text("api")
}

// decLinksBack has a chain in which each asks for the next, and for k of the links a wagon that would
// close it to a ring if its offer were followed too. The first secret or the last one is written first.
func decLinksBack(n, k int, turned, lastFirst bool) string {
	d := decText{turned: turned}
	secret := func(i int) { d.secret(d.id("x", i), fmt.Sprintf("X%d", i+1), fmt.Sprintf("X%d", i)) }
	first := []int{0, n}
	if lastFirst {
		first = []int{n, 0}
	}
	for _, i := range first {
		secret(i)
	}
	for i := 1; i < n; i++ {
		secret(i)
	}
	for i := range n + 1 {
		d.entry(d.id("l", i), d.id("x", i), d.id("d", i))
		d.secret(d.id("d", i), fmt.Sprintf("X%d", i), fmt.Sprintf("X%d", i+2))
		if i < n {
			d.entry(d.id("m", i), d.id("d", i), d.id("x", i+1))
		}
		if i < min(n, k) {
			d.entry(d.id("r", i), d.id("x", i))
			d.wagon(d.id("W", i), d.id("r", i), d.id("x", i+1))
		}
	}
	// The wagons come last, as in the file in which the order was seen to matter.
	return "name: s\nsecrets:\n" + d.secrets.String() + "entries:\n" + d.entries.String() + "seams:\n" + d.seams.String() + placedAlike([]string{d.id("l", 0)})
}

// decDeep has a ring in which every change takes away the reason for another one: s moves, and w need
// not, and so u and the next s need not. A thing that stays starts it, and so it comes to rest,
// two of the ring after each other. Behind the first w is a chain of k.
func decDeep(n, k int, turned bool) string {
	d := decText{turned: turned}
	var brought, holds []string
	for i := range n {
		next := (i + 1) % n
		s, w, u := d.id("s", i), d.id("w", i), d.id("u", i)
		d.entry(d.id("l", i), w, u)
		d.entry(d.id("m", i), u, d.id("s", next))
		d.secret(s, fmt.Sprintf("Y%d", i), fmt.Sprintf("F%d", i))
		d.secret(w, fmt.Sprintf("Y%d", i), fmt.Sprintf("Z%d", i))
		d.secret(u, fmt.Sprintf("Z%d", i), fmt.Sprintf("Y%d", next))
		brought, holds = append(brought, s), append(holds, w)
	}
	d.secret("t", "Y0", "")
	d.wagon("W", "api", append(brought, "t")...)
	d.entry("api", holds...)
	for i := range k {
		name := fmt.Sprintf("V%d", i)
		if before := d.id("v", i-1); i == 0 {
			name = "Z0"
			d.entry(d.id("b", i), d.id("w", 0), d.id("v", i))
		} else {
			d.entry(d.id("b", i), before, d.id("v", i))
		}
		d.secret(d.id("v", i), name, fmt.Sprintf("V%d", i+1))
	}
	return d.text("api")
}

// decOwnWays has a chain of n+2, each of which asks for the next, and k wagons. Each brings the entry
// of its own one that holds the name of a place near the end, and one that this place asks to move and
// that is to get the name with which the chain starts. That name is held in the entry of the wagon. So
// with each wagon the chain leads back to its start, and with no other one. With needs the end leads
// back there too, through as many changes that are each needed only if the one before is not: what
// takes the need away comes with every wagon.
func decOwnWays(n, k, needs int, turned bool) string {
	d := decText{turned: turned}
	n += 2
	for i := range n {
		d.secret(d.id("c", i), fmt.Sprintf("Y%d", i), fmt.Sprintf("Y%d", i+1))
		if i > 0 {
			d.entry(d.id("l", i), d.id("c", i-1), d.id("c", i))
		}
	}
	var movers, takers []string
	for i := range needs {
		s, w, u := d.id("s", i), d.id("w", i), d.id("u", i)
		name, next, to := fmt.Sprintf("S%d", i), fmt.Sprintf("S%d", i+1), d.id("s", i+1)
		if i == 0 {
			name = fmt.Sprintf("Y%d", n)
			d.entry("onward", d.id("c", n-1), s)
		}
		if i == needs-1 {
			next, to = "Y0", d.id("c", 0)
		}
		d.secret(s, name, fmt.Sprintf("F%d", i))
		d.secret(w, name, fmt.Sprintf("Z%d", i))
		d.secret(u, fmt.Sprintf("Z%d", i), next)
		d.entry(d.id("m", i), w, u)
		d.entry(d.id("o", i), u, to)
		movers, takers = append(movers, w), append(takers, s)
	}
	for j := range k {
		place := n - 2 - j%min(n-2, 100)
		a, b, e := d.id("a", j), d.id("b", j), d.id("e", j)
		d.secret(a, fmt.Sprintf("Y%d", place), "")
		d.secret(b, fmt.Sprintf("Y%d", place+1), "Y0")
		d.entry(d.id("r", j), d.id("c", place), b)
		d.entry(e, append([]string{d.id("c", 0), d.id("c", place)}, movers...)...)
		fmt.Fprintf(&d.seams, "  %s: {provider: %s, uses: [%s]}\n", d.id("W", j), e, strings.Join(append([]string{a, b}, takers...), ", "))
	}
	return d.text(d.id("e", 0))
}

func decAlways(int) bool { return true }

// decFamily is a kind of file with n changes that follow one another and something of the size k.
type decFamily struct {
	name string
	n, k int // twice both still fits the budget of an earlier version
	text func(n, k int, turned bool) string
}

var decFamilies = []decFamily{
	{"a ring with several ways in", 320, 320, func(n, k int, turned bool) string { return decWaysInto(n, k, turned, decAlways, true) }},
	{"a ring whose last way in goes", 320, 320, func(n, k int, turned bool) string {
		return decWaysInto(n, k, turned, func(i int) bool { return i%2 == 1 }, true)
	}},
	{"a ring with a link that is not made", 320, 320, func(n, k int, turned bool) string { return decWaysInto(n, k, turned, decAlways, false) }},
	{"one name that many seek", 600, 600, func(n, k int, turned bool) string {
		d := decText{turned: turned}
		all := append(d.minds(n, func(int) string { return "Z" }), "p")
		d.secret("p", "Z", "END")
		for i := range k {
			d.secret(d.id("q", i), fmt.Sprintf("Q%d", i), "Z")
			all = append(all, d.id("q", i))
		}
		d.entry("together", all...)
		return d.text("api")
	}},
	{"one that many ask to move", 600, 600, func(n, k int, turned bool) string {
		d := decText{turned: turned}
		for i, w := range d.minds(n, func(int) string { return "Z" }) {
			d.entry(d.id("b", i), w, "p")
		}
		d.secret("p", "Z", "END")
		for i := range k {
			d.secret(d.id("q", i), fmt.Sprintf("Q%d", i), "Z")
			d.entry(d.id("c", i), d.id("q", i), "p")
		}
		return d.text("api")
	}},
	{"links back that are not made", 512, 512, func(n, k int, turned bool) string { return decLinksBack(n, k, turned, false) }},
	{"links back that are not made, the last one first", 512, 512, func(n, k int, turned bool) string { return decLinksBack(n, k, turned, true) }},
	{"a ring that goes to and fro, and what follows it", 320, 320, decDeep},
	{"a chain that each wagon closes for itself", 600, 100, func(n, k int, turned bool) string { return decOwnWays(n, k, 0, turned) }},
	{"the same, with a way back through 13 that are needed if one is not", 300, 100, func(n, k int, turned bool) string { return decOwnWays(n, k, min(n, 13), turned) }},
	{"the same, with a way back through 24", 300, 100, func(n, k int, turned bool) string { return decOwnWays(n, k, min(n, 24), turned) }},
}

// atFour are the two sizes of a family, each with its double.
func (f decFamily) atFour() [4][2]int {
	return [4][2]int{{f.n, f.k}, {2 * f.n, f.k}, {f.n, 2 * f.k}, {2 * f.n, 2 * f.k}}
}

// TestDecisionOfSuccessiveChanges: small ones of these files are held to the editor and the count.
func TestDecisionOfSuccessiveChanges(t *testing.T) {
	for _, f := range someOf(decFamilies) {
		t.Run(f.name, func(t *testing.T) {
			h := newHeldOutcomes()
			for n := 1; n <= 4; n++ {
				for k := 2; k <= 3; k++ {
					for _, turned := range []bool{false, true} {
						if text := f.text(n, k, turned); formerPlan(text) == nil || len(severalOf(originsOf(t, read(t, text).Tree))) > 0 {
							t.Fatalf("the old parser refuses it, or a name comes twice\n%s", text)
						} else {
							h.look(t, noRandom(), text, func(*handFile) string { return "small" })
						}
					}
				}
			}
			h.report(t)
			if h.way("small").groups == 0 {
				t.Error("no groups")
			}
		})
	}
}

// TestDecisionWorkOfSuccessiveChanges: each such file gets its hundred findings, and the steps grow
// as the file does, whichever of the two sizes grows.
func TestDecisionWorkOfSuccessiveChanges(t *testing.T) {
	for _, f := range decFamilies[:min(len(decFamilies), familiesOfWork)] {
		t.Run(f.name, func(t *testing.T) {
			var steps, size [4]int
			for i, at := range f.atFour() {
				text := f.text(at[0], at[1], false)
				c := costOf(t, text)
				steps[i], size[i] = c.steps, len(text)
				if tooLarge(c.found) || len(c.found) != 100 {
					t.Errorf("%d and %d, %d bytes: %d steps, %d findings, too large %t", at[0], at[1], len(text), c.steps, len(c.found), tooLarge(c.found))
				}
				turned := costOf(t, f.text(at[0], at[1], true))
				if !decWithin(c.steps, turned.steps, 5) || len(turned.found) != len(c.found) {
					t.Errorf("%d and %d: %d steps, and %d with the ids turned round; %d and %d findings", at[0], at[1], c.steps, turned.steps, len(c.found), len(turned.found))
				}
				asks := newLoaderAsks(t, text)
				h := asks.hints(maxWork)
				hints := answersIn(h, asks.pointers)
				for _, wagon := range []string{"/seams/W/uses", "/seams/" + (&decText{}).id("W", 0) + "/uses"} {
					if rule, _ := h.Hint(wagon, false); slices.Contains(asks.pointers, wagon) && hints[wagon] == rule {
						t.Errorf("%d and %d, with a version: the rule alone, after %d steps", at[0], at[1], maxWork-leftOf(h))
					}
				}
			}
			t.Logf("at %v: %v steps for %v bytes", f.atFour(), steps, size)
			for i := 1; i < 4; i++ {
				if more, text := float64(steps[i])/float64(steps[0]), float64(size[i])/float64(size[0]); more > 1.35*text {
					t.Errorf("%.2f times the text takes %.2f times the steps", text, more)
				}
			}
		})
	}
}

// decWithin says whether two numbers differ by no more than a part in a hundred.
func decWithin(a, b, percent int) bool { return 100*max(a, b) <= (100+percent)*min(a, b) }

// TestDecisionInBothOrders: which secret is written first changes neither what is said nor the work.
func TestDecisionInBothOrders(t *testing.T) {
	const n = 1024
	type said struct{ code, pointer, message, hint string }
	of := func(found diag.Diagnostics) []said {
		var out []said
		for _, d := range found {
			out = append(out, said{d.Code, d.Pointer, d.Message, d.Hint})
		}
		slices.SortFunc(out, func(a, b said) int { return strings.Compare(a.code+a.pointer, b.code+b.pointer) })
		return out
	}
	texts := [2]string{decLinksBack(n, n, false, false), decLinksBack(n, n, false, true)}
	one, other := costOf(t, texts[0]), costOf(t, texts[1])
	t.Logf("%d bytes: %d steps and %d", len(texts[0]), one.steps, other.steps)
	if len(texts[0]) != len(texts[1]) || len(one.found) != 100 || len(other.found) != 100 || !decWithin(one.steps, other.steps, 5) {
		t.Errorf("%d and %d findings, too large %t and %t", len(one.found), len(other.found), tooLarge(one.found), tooLarge(other.found))
	} else if !slices.Equal(of(one.found), of(other.found)) {
		t.Error("the findings are others, or their hints")
	}
	hints := [2]map[string]string{newLoaderAsks(t, texts[0]).answers(t), newLoaderAsks(t, texts[1]).answers(t)}
	if !maps.Equal(hints[0], hints[1]) {
		t.Error("with a version the hints are others")
	}
}
