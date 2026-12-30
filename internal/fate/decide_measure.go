package fate

// The work for the groups of a batch is bounded by the size of what is looked at, and not by a
// product of two sizes. effort has these sizes, each thing counted once where it is kept, and
// not as often as it is looked at. bound says how many steps they allow.

// effort is what the groups of a batch are worked out from.
type effort struct {
	steps int // that it took
	roots int // the proposals
	limit int // of the rounds, and rounds are the most that a proposal took
	// nodes are those of the order, and what else there is at the names that a group has a part
	// in. deps are the leads between them, with the conflicts of the proposals. The order in which
	// many proposals come to the batches is found by looking at the same nodes and leads once more.
	nodes, deps int
	// inRings and inMixed count the nodes and leads in the parts of several, as far as the batch
	// comes to them, and what the routes and supplies there read. open counts the same of what is
	// in question for a proposal, for each choice that is tried for it.
	inRings, inMixed, open int
	// again is the size of the knots, see decide_unite.go, once for each proposal of the batch, and in a
	// mixed part once for every two rounds that there can be, and once more. A node of a knot is looked at
	// again in a spread only when a proposal comes to it that was not there. None leaves the low bound
	// between the rounds, so that all of them together count as one spread of it, beside one of the high
	// bound for each, and a ring has one of both. Nothing else is looked at again for one proposal after
	// another.
	again  int
	passes int // the most times that one spread went through a knot
	rounds int
	tries  int // all choices of all proposals
}

// These say how many steps there are at most for each thing of a size. bound is
//
//	16 (N + E) + 4 E(rings) + 4 L E(mixed) + 6 E(open) + 4 E(again)
//
// for the nodes N, the leads E and the limit L of the rounds, each size added up over the batches.
const (
	stepsOfSize  = 16
	stepsOfRing  = 4
	stepsOfMixed = 4
	stepsOfTry   = 6
	stepsOfAgain = 4
)

func (e effort) bound() int {
	return stepsOfSize*(e.nodes+e.deps) + stepsOfRing*e.inRings + stepsOfMixed*e.limit*e.inMixed + stepsOfTry*e.open + stepsOfAgain*e.again
}

// plus is the effort of two batches of a call together.
func (e effort) plus(o effort) effort {
	return effort{
		steps: e.steps + o.steps, roots: e.roots + o.roots, limit: o.limit, nodes: e.nodes + o.nodes, deps: e.deps + o.deps,
		inRings: e.inRings + o.inRings, inMixed: e.inMixed + o.inMixed, open: e.open + o.open,
		rounds: max(e.rounds, o.rounds), tries: e.tries + o.tries, again: e.again + o.again, passes: max(e.passes, o.passes),
	}
}
