package fate

import (
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// What the tests of the decisions read of a verdict they read here, so that they rest on what
// a field means and not on how it is kept.

// outsideAct is what a change does that is none of a group: it brings a thing to an entry, or
// gives it another name.
type outsideAct struct {
	brings      bool
	section, id string
	entry       string
}

// besideOf is what a chain says of a change that is none of its group: the taker is what needs
// that change, and the owner the other one of the pair.
func besideOf(c *chain) *conflict {
	if c.beside == nil {
		return nil
	}
	return &c.beside.conflict
}

// besideWith is what that change does, and besideAsked whether another finding asks for it.
func besideWith(c *chain) outsideAct {
	if c.beside == nil {
		return outsideAct{}
	}
	return outsideOf(c.beside.does)
}

func outsideOf(a act) outsideAct {
	return outsideAct{a.brings, a.source.section, a.source.id, a.entry}
}

func besideAsked(c *chain) bool { return c.beside != nil && c.beside.asked }

// mootOf are the names of the change itself that its group gives to nothing.
func mootOf(c *chain) []cell { return c.moot }

// viaOf is the change that would bring the taker of a conflict to its entry, or nil.
func viaOf(c conflict) *outsideAct {
	if c.via == nil {
		return nil
	}
	out := outsideOf(*c.via)
	return &out
}

// endsUnsettled is the end of a group that cannot be settled.
const endsUnsettled = endsOpen

// apartFromOrder is a verdict in which nothing follows from the order of the findings: of what
// is beside a group no more than the entry and the name. The findings of a file that states its
// version come in the order of the rows, and the others in the public one.
func apartFromOrder(v verdict) verdict {
	reasons := v.reasons
	v.reasons = nil
	for _, r := range reasons {
		if r.names != nil && r.names.viaAsked != nil {
			names := *r.names
			names.viaAsked = nil // the first of several findings that ask is one by their order
			r.names = &names
		}
		if r.names != nil && r.names.chain != nil && r.names.chain.beside != nil {
			names, c := *r.names, *r.names.chain
			c.beside = &beside{conflict: conflict{cell: c.beside.cell}}
			names.chain, r.names = &c, &names
		}
		v.reasons = append(v.reasons, r)
	}
	return v
}

// counselOfHint is what the hints of a value have decided of the finding of a row, once a hint
// for its pointer was asked for.
func counselOfHint(h *Hints, r *row, pointer string) (counsel, bool) {
	c, there := h.told[answer{r, pointer}]
	return c, there && c.f != nil
}

// returnedAre tells a source of hints which parts the caller returns, as the loader does.
func returnedAre(h *Hints, pointers []string) { h.Returned(pointers) }

// budgetOf and leftOf set and read the budget of the hints of a whole value.
func budgetOf(h *Hints, steps int) { h.work = newWork(steps) }

func leftOf(h *Hints) int { return h.work.left }

// besideDetail is the detail of the source that the change beside a group brings or names.
func besideDetail(c *chain) string {
	if c.beside == nil {
		return ""
	}
	return c.beside.does.source.detail
}

// openWhyOf is why the group of a chain is not settled: 0 where it is, else 1 no set,
// 2 several, 3 more than six in question, 4 the round limit, 5 the work for the groups ran out.
func openWhyOf(c *chain) int { return int(c.open) }

// roundLimitOf is the product's round limit.
func roundLimitOf() int { return roundLimit }

// groupMeasure is what the product says of the work for the groups of one call.
type groupMeasure struct {
	steps               int // charged inside outcomes
	nodes, deps         int // N and E
	ringDeps, mixedDeps int
	roots               int // findings worked out, over all batches
	rounds              int // the most rounds any finding took in any mixed part
	tries, openDeps     int
	knotDeps            int // the size of the knots of a batch, times its findings (and the limit)
	passes              int // the most times that one spread went through a knot, or 0 without one
	bound               int // the form of the contract, with the product's constants
}

// groupMeasureOf runs the uncut check on a text and returns the measure; with limit > 0 the
// round limit is that for this run alone.
func groupMeasureOf(t *testing.T, text string, limit int) groupMeasure {
	t.Helper()
	f := fileOf(t, text)
	f.work = unlimited()
	var hits []hit
	for _, one := range f.findings() {
		hits = append(hits, one.hit)
	}
	m := f.met(hits)
	if m.names == nil {
		return groupMeasure{}
	}
	if limit > 0 {
		m.names.limit = limit
	}
	numbers := make([]int, len(hits))
	for i := range numbers {
		numbers[i] = i
	}
	m.concluded(numbers)
	var all effort
	for _, e := range m.names.efforts {
		all = all.plus(e)
	}
	return groupMeasure{
		steps: all.steps + m.names.sorting, nodes: all.nodes, deps: all.deps, ringDeps: all.inRings, mixedDeps: all.inMixed,
		roots: all.roots, rounds: all.rounds, tries: all.tries, openDeps: all.open, knotDeps: all.again, passes: all.passes, bound: all.bound(),
	}
}

// roundsOf is how many rounds the finding of a chain took in the mixed part where it took most.
func roundsOf(c *chain) int { return c.rounds }

// groupStepsOf is, for what one call without a version returns and with a budget that does not
// run out: the steps charged before the optional work for the groups begins, and the steps of
// that work.
func groupStepsOf(t *testing.T, text string) (before, groups int) {
	t.Helper()
	f := fileOf(t, text)
	f.work = unlimited()
	start := f.work.left
	r := f.report()
	r.met.counsels(r.returned)
	if r.met.names != nil {
		groups = r.met.names.optional
	}
	return start - f.work.left - groups, groups
}

// unversionedWithin is the report of the check without a version with a budget of that many steps.
func unversionedWithin(t *testing.T, text string, steps int) diag.Diagnostics {
	t.Helper()
	f := fileOf(t, text)
	f.work = newWork(steps)
	return unversioned(f)
}
