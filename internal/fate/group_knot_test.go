package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// grpKnot has a chain of n secrets that each take the name of the next one, and wagons that each
// come into it at a place of their own near its end. From there a secret leads back to the first of
// the chain, but only by an entry that this one wagon brings it to. So each wagon goes the whole way
// again, and not together with another one. With links the way back also goes through as many
// changes of which each is needed only if the one before it is not. old says that the wagons have
// all that the old format asks for. With stairs a wagon does not come to the first change at once:
// each comes in one step after the one before it, and goes back over all steps before that, one by one.
func grpKnot(n, wagons, links int, old, stairs bool) string {
	var seams, entries, secrets strings.Builder
	end := "END"
	var held, brought string
	if links > 0 {
		end = "Y0"
		fmt.Fprintf(&entries, "  k: {uses: [c%d, w0]}\n  y0: {uses: [u%d, y]}\n  y1: {uses: [y, c0]}\n", n-1, links-1)
		fmt.Fprintf(&secrets, "  y: {from: env, name: Y%d, path: H0}\n", links)
		for i := range links {
			fmt.Fprintf(&secrets, "  w%d: {from: env, name: Y%d, path: V%d}\n  u%d: {from: env, name: V%d, path: Y%d}\n", i, i, i, i, i, i+1)
			fmt.Fprintf(&entries, "  m%d: {uses: [w%d, u%d]}\n", i, i, i)
			if i > 0 {
				fmt.Fprintf(&secrets, "  s%d: {from: env, name: Y%d, path: F%d}\n", i, i, i)
				fmt.Fprintf(&entries, "  n%d: {uses: [u%d, s%d]}\n", i, i-1, i)
				held, brought = held+", w"+decimal(i), brought+", s"+decimal(i)
			}
		}
	}
	for i := range n {
		to := "H" + decimal(i+1)
		if i == n-1 {
			to = end
		} else {
			fmt.Fprintf(&entries, "  l%d: {uses: [c%d, c%d]}\n", i, i, i+1)
		}
		fmt.Fprintf(&secrets, "  c%d: {from: env, name: H%d, path: %s}\n", i, i, to)
	}
	for j := range wagons {
		at := n - 1 - wagons + j
		if j == 0 || j == wagons-1 { // so that the order begins there, whichever way the lines go
			at = 0
		}
		at0 := ", c" + decimal(at)
		if at == 0 {
			at0 = ""
		}
		if stairs {
			// p is the place of a step, two before that of the next one, so that no wagon reaches a lower step at once.
			step := func(k int) int { return n - 1 - 2*(wagons-k) }
			fmt.Fprintf(&secrets, "  z%d: {from: env, name: H%d}\n", j, step(j))
			up, holds := "", "c0, c"+decimal(step(j))
			to := 0
			if j > 0 {
				to = step(j - 1)
			}
			fmt.Fprintf(&secrets, "  d%d: {from: env, name: H%d, path: H%d}\n", j, step(j)+1, to)
			fmt.Fprintf(&entries, "  g%d: {uses: [c%d, d%d]}\n", j, step(j), j)
			for k := range j + 1 {
				up += ", d" + decimal(k)
				if k < j {
					holds += ", c" + decimal(step(k))
				}
			}
			fmt.Fprintf(&seams, "  W%d: {provider: b%d, uses: [z%d%s%s]}\n", j, j, j, up, brought)
			fmt.Fprintf(&entries, "  b%d: {uses: [%s%s]}\n", j, holds, held)
			continue
		}
		fmt.Fprintf(&secrets, "  d%d: {from: env, name: H%d, path: H0}\n  z%d: {from: env, name: H%d}\n", j, at+1, j, at)
		if old {
			fmt.Fprintf(&seams, "  W%d: {impl: x, path: b%d, uses: [z%d, d%d%s]}\n", j, j, j, j, brought)
			fmt.Fprintf(&entries, "  b%d: {path: b%d, uses: [c0%s%s]}\n", j, j, at0, held)
		} else {
			fmt.Fprintf(&seams, "  W%d: {provider: b%d, uses: [z%d, d%d%s]}\n", j, j, j, j, brought)
			fmt.Fprintf(&entries, "  b%d: {uses: [c0%s%s]}\n", j, at0, held)
		}
		fmt.Fprintf(&entries, "  g%d: {uses: [c%d, d%d]}\n", j, at, j)
	}
	return "name: s\nseams:\n" + seams.String() + "entries:\n" + entries.String() + "secrets:\n" + secrets.String() + dockerRuns("b0")
}

// grpKnotOf is the largest of these files that is no longer than some bytes.
func grpKnotOf(bytes, wagons, links int, old, stairs bool) string {
	from, to := 2*wagons+3, bytes/40
	for from < to {
		if n := (from + to + 1) / 2; len(grpKnot(n, wagons, links, old, stairs)) <= bytes {
			from = n
		} else {
			to = n - 1
		}
	}
	return grpKnot(from, wagons, links, old, stairs)
}

// TestGroupsOfKnots: files in which each of the first findings goes the whole way through the same
// changes on its own keep to the bound, and are still told what to do.
func TestGroupsOfKnots(t *testing.T) {
	for _, c := range []struct {
		wagons, links int
		old           bool
	}{{100, 0, false}, {100, 13, false}, {100, 24, false}, {33, 0, true}, {33, 13, true}, {33, 24, true}} {
		if !slices.Contains(grpLinksTaken, c.links) {
			continue
		}
		for _, size := range grpKnotSizes {
			t.Run(fmt.Sprintf("%d wagons, %d links, %d bytes", c.wagons, c.links, size), func(t *testing.T) {
				text := grpKnotOf(size, c.wagons, c.links, c.old, false)
				if formerPlan(text) == nil {
					t.Fatal("the old parser refuses it")
				}
				for order, text := range []string{text, grpTurned(text)} {
					m, _ := grpReturned(t, text, nil)
					t.Logf("order %d: %.2f of the bound, %+v", order, float64(m.steps)/float64(m.bound()), m)
					if m.steps > m.bound() || m.again == 0 || m.roots < 33 || (m.inMixed > 0) != (c.links > 0) {
						t.Errorf("order %d: %+v", order, m)
					}
					found := unversionedOf(t, text)
					if codes(found)[diag.DefinitionTooLarge.String()] > 0 || len(found) != 100 {
						t.Errorf("order %d: %d findings, %v", order, len(found), codes(found))
					}
				}
			})
		}
	}
}

// TestGroupsOfStairs: files with a knot in which one finding after another comes to the start, each one
// time more through the knot than the one before it.
func TestGroupsOfStairs(t *testing.T) {
	for _, links := range grpLinksTaken {
		for _, size := range grpStairSizes {
			t.Run(fmt.Sprintf("%d links, %d bytes", links, size), func(t *testing.T) {
				text := grpKnotOf(size, 100, links, false, true)
				if formerPlan(text) == nil {
					t.Fatal("the old parser refuses it")
				}
				for order, text := range []string{text, grpTurned(text)} {
					m, _ := grpReturned(t, text, nil)
					t.Logf("order %d: %.2f of the bound, %+v", order, float64(m.steps)/float64(m.bound()), m)
					if m.steps > m.bound() || m.passes < 90 {
						t.Errorf("order %d: %+v", order, m)
					}
					found := unversionedOf(t, text)
					if codes(found)[diag.DefinitionTooLarge.String()] > 0 || len(found) != 100 {
						t.Errorf("order %d: %d findings, %v", order, len(found), codes(found))
					}
				}
			})
		}
	}
}
