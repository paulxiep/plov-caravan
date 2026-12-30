package fate

import (
	"cmp"
	"slices"
)

// A proposal that needs others to change with it leads to them, and they to more. Which
// changes that is, its group, is worked out here for a batch of proposals at once: each has
// one bit, and the bits go along the order of decide_order.go.
//
// A change can end a receipt that others are there for, and so they can be needed no more.
// So two things are worked out of each node: for whom it is certainly there, the low bound, and
// for whom it possibly is, the high one. A receipt counts in the low one if what ends it is
// not even in the high one, and in the high one if what ends it is not in the low one. In the
// order all of that is known before it is asked for, and each node is worked out once. Only in
// a mixed part it is not, and there the two are worked out in turns: each round makes the
// low bound larger and the high one smaller, until a round finds what the one before had, or
// there were roundLimit of them. What is between the two bounds in the end is in question. See
// decide_rest.go.

// grouping works out the groups of one batch after another.
type grouping struct {
	*judging
	*order
	roots []int // the changes that the proposals of the batch are
	// followed are those that no part is given up for.
	followed          rootSet
	low, high         bounds
	intoLow, intoHigh inputs
	// inGroup has for each change the proposals whose group it is in, and members the changes that
	// are in any.
	inGroup bounds
	members []int
	// open are the proposals for which nothing is settled, with the reason.
	open   rootSet
	why    [maxRoots]whyOpen
	rounds [maxRoots]int // the most that a mixed part took
	inner  []bool        // see region
	index  []int32
	// united and knots are those of all parts, see region.
	united []int
	knots  [][]int
	effort effort
}

func (w *judging) grouping() *grouping {
	g := &grouping{judging: w, order: newOrder(w.receipts.graph())}
	for _, of := range []*bounds{&g.low, &g.high, &g.intoLow.called, &g.intoLow.ended, &g.intoHigh.called, &g.intoHigh.ended} {
		*of = make(bounds, g.size)
	}
	g.inGroup, g.inner, g.index = make(bounds, g.routes), make([]bool, g.size), make([]int32, g.size)
	return g
}

// forget makes room for the next batch.
func (s *space) forget() {
	s.holding.forget(s.d, s.nodes)
	g := s.grouping
	for _, c := range g.members {
		g.inGroup[c] = rootSet{}
	}
	for _, node := range g.nodes {
		for _, of := range []bounds{g.low, g.high, g.intoLow.called, g.intoLow.ended, g.intoHigh.called, g.intoHigh.ended} {
			of[node] = rootSet{}
		}
	}
	g.members, g.united, g.knots = g.members[:0], g.united[:0], g.knots[:0]
}

// begin takes the next batch, once the last one is forgotten.
func (g *grouping) begin(roots []int) {
	g.roots, g.open, g.followed = roots, rootSet{}, firstRoots(len(roots))
	g.why, g.rounds = [maxRoots]whyOpen{}, [maxRoots]int{}
	g.arrange(roots, g.f.work)
	g.effort = effort{limit: g.limit, roots: len(roots), nodes: len(g.nodes), deps: len(g.leads)}
}

// inTurn sorts many proposals by the order, so that those that lead to the same are worked out
// together, wherever they stand in the file.
func (s *space) inTurn(roots []ref) []ref {
	s.forget()
	g := s.grouping
	numbers := g.d.numbers(roots)
	g.f.work.take(len(numbers))
	slices.SortStableFunc(numbers, func(a, b int) int { return cmp.Compare(g.d.firstSupply(a), g.d.firstSupply(b)) })
	g.arrange(numbers, g.f.work)
	g.followed = only(0) // all of them as one, only to see where they come through a ring
	for _, c := range numbers {
		g.intoHigh.called[c] = g.followed
	}
	for i := range g.parts {
		p := &g.parts[i]
		nodes := g.nodes[p.from:p.to]
		if p.kind == isPlain {
			g.alone(nodes[0])
		} else {
			r := g.regionOf(g.putInOrder(p.span), g.inner, g.index, g.f.work)
			r.spread(g.high, g.intoHigh, g.low, false, g.followed)
			r.leave()
		}
		for _, node := range nodes {
			g.passOn(node, i)
		}
	}
	slices.SortFunc(roots, func(a, b ref) int { return cmp.Compare(g.at[g.d.number[a]], g.at[g.d.number[b]]) })
	return roots
}

// firstSupply is the first supply that a change has to do with. The supplies come by entry and
// name, and so this does not depend on the order of the file.
func (d *receipts) firstSupply(change int) int {
	c := &d.changes[change]
	if len(c.names) > 0 {
		return c.names[0]
	}
	if len(c.brings) > 0 && len(d.routes[c.brings[0]].supplies) > 0 {
		return d.routes[c.brings[0]].supplies[0]
	}
	return len(d.supplies)
}

// find works out the groups.
func (g *grouping) find() {
	for i, c := range g.roots {
		g.intoLow.called[c] = g.intoLow.called[c].or(only(i))
		g.intoHigh.called[c] = g.intoHigh.called[c].or(only(i))
	}
	for i := range g.parts {
		p := &g.parts[i]
		if g.f.work.out {
			return
		}
		nodes := g.nodes[p.from:p.to]
		if p.kind == isPlain {
			g.alone(nodes[0])
		} else {
			r := g.regionOf(g.putInOrder(p.span), g.inner, g.index, g.f.work)
			g.unite(r)
			if p.kind == isRing {
				g.effort.inRings += r.size()
				g.effort.again += len(g.roots) * r.inKnots
				r.spread(g.low, g.intoLow, g.high, false, g.followed)
				r.spread(g.high, g.intoHigh, g.low, false, g.followed)
			} else {
				g.effort.inMixed += r.size()
				g.effort.again += (g.limit/2 + 1) * len(g.roots) * r.inKnots
				g.inTurns(r)
			}
			g.effort.passes = max(g.effort.passes, r.passes)
			r.leave()
		}
		for _, node := range nodes {
			g.passOn(node, i)
		}
	}
	g.settle()
}

// alone works out a node that does not depend on itself.
func (g *grouping) alone(node int) {
	w := g.f.work
	of := func(out bounds, in inputs, by bounds) rootSet {
		switch {
		case g.isSupply(node):
			return g.counted(node, out, in.ended[node], w)
		case g.isRoute(node):
			return in.called[node].or(g.d.standing(node-g.routes, by, nil, w))
		}
		w.take(1)
		return in.called[node]
	}
	g.low[node] = of(g.low, g.intoLow, g.high).and(g.followed)
	g.high[node] = of(g.high, g.intoHigh, g.low).and(g.followed)
}

// passOn tells what depends on a node of a part, and is in none of the same, what is known of it.
func (g *grouping) passOn(node, part int) {
	g.f.work.take(1 + len(g.from(node)))
	for _, l := range g.from(node) {
		switch {
		case int(g.part[l.to]) == part:
		case l.against:
			g.intoLow.ended[l.to] = g.intoLow.ended[l.to].or(g.high[node])
			g.intoHigh.ended[l.to] = g.intoHigh.ended[l.to].or(g.low[node])
		default: // of two changes that make a way the later one finds the other one known
			low, high := g.low[node], g.high[node]
			if l.also != itself {
				low, high = low.and(g.low[l.also]), high.and(g.high[l.also])
			}
			g.intoLow.called[l.to] = g.intoLow.called[l.to].or(low)
			g.intoHigh.called[l.to] = g.intoHigh.called[l.to].or(high)
		}
	}
}

// inTurns works out a mixed part. A proposal that has come to rest in it takes no part in the
// further rounds, and one that has not after the last one is followed no more.
// The low bound goes on from that of the round before: it only grows, since the high one only gets
// smaller, and so ever less is ended or taken away by it.
func (g *grouping) inTurns(r *region) {
	active := g.followed
	r.spread(g.high, g.intoHigh, g.low, false, active)
	var reached rootSet
	for _, node := range r.nodes {
		if g.isEdit(node) {
			reached = reached.or(g.high[node])
		}
	}
	before := make([]rootSet, len(r.nodes))
	for round := 1; round <= g.limit && active.any() && !g.f.work.out; round++ {
		r.spread(g.low, g.intoLow, g.high, true, active)
		var altered rootSet
		g.f.work.take(len(r.nodes))
		for i, node := range r.nodes {
			if g.isEdit(node) {
				altered = altered.or(g.low[node].without(before[i]))
				before[i] = g.low[node]
			}
		}
		active.and(reached).each(func(root int) bool {
			g.rounds[root] = max(g.rounds[root], round)
			return true
		})
		if active = active.and(altered); active.any() {
			r.empty(g.high, active)
			r.spread(g.high, g.intoHigh, g.low, true, active)
		}
	}
	g.giveUp(active, openCutOff)
	g.followed = g.followed.without(active)
}

// unite makes units of a part, and notes what the search for rings needs of them.
func (g *grouping) unite(r *region) {
	r.unite(
		func(node int) bool { return g.intoLow.ended[node].or(g.intoHigh.ended[node]).any() },
		func(node int) bool { return g.high[node].any() },
	)
	g.united, g.knots = append(g.united, r.united...), append(g.knots, r.knots...)
}

func (g *grouping) giveUp(some rootSet, why whyOpen) {
	g.open = g.open.or(some)
	some.each(func(root int) bool { g.why[root] = why; return true })
}
