package fate

// Each group that there can be has all of the low bound and nothing outside the high one. What
// is between the two is in question, over all that a proposal leads to, and where that is
// little each choice of it is tried. One that leads to itself and to nothing else, when what it
// ends does not count, is the group if it is the only one.

// mostInQuestion is for how many changes in question each choice is tried.
const mostInQuestion = 6

// settle takes the bounds for groups where they are the same, and tries what is in question.
func (g *grouping) settle() {
	var question [maxRoots][]int
	var unsure, tooMany rootSet
	g.f.work.take(len(g.nodes))
	for _, c := range g.nodes {
		if !g.isEdit(c) {
			continue // a way is made whenever what it is made of is
		}
		g.high[c].without(g.low[c]).and(g.followed).without(tooMany).each(func(root int) bool {
			if len(question[root]) == mostInQuestion {
				tooMany = tooMany.or(only(root))
			} else {
				question[root] = append(question[root], c)
			}
			unsure = unsure.or(only(root))
			return g.f.work.take(1)
		})
	}
	g.giveUp(tooMany, openTooMany)
	if unsure = unsure.without(tooMany); unsure.any() && !g.f.work.out {
		g.choose(unsure, &question)
	}
	settled := g.followed.without(g.open)
	for _, c := range g.nodes {
		if c >= g.routes {
			continue
		}
		if in := g.low[c].and(settled); in.any() {
			g.inGroup[c] = in
			g.members = append(g.members, c)
		}
	}
}

// choose tries each choice for some proposals. Only what is in question for one of them is
// worked out again, since all else is the same with each choice.
func (g *grouping) choose(some rootSet, question *[maxRoots][]int) {
	w := g.f.work
	var nodes []int
	tried, found, never, won := make(bounds, g.size), make(bounds, g.size), make(bounds, g.size), make(bounds, g.size)
	inQuestion := func(node int) rootSet { return g.high[node].without(g.low[node]) }
	w.take(2 * len(g.nodes))
	for _, node := range g.nodes {
		tried[node], found[node] = g.low[node], g.low[node]
		if inQuestion(node).and(some).any() {
			nodes = append(nodes, node)
			never[node] = everyRoot.without(g.high[node])
		}
	}
	all := nodes
	var r *region
	var once, twice, before rootSet
	size := 0
	for choice := 0; choice < 1<<mostInQuestion && !w.out; choice++ {
		var trying rootSet
		some.without(twice).each(func(root int) bool {
			if choice < 1<<len(question[root]) {
				trying = trying.or(only(root))
			}
			return true
		})
		if !trying.any() {
			break
		}
		if trying != before { // what is in question only for others is not looked at any more
			var still []int
			w.take(len(nodes))
			for _, node := range nodes {
				if inQuestion(node).and(trying).any() {
					still = append(still, node)
				} else {
					tried[node], found[node] = g.low[node], g.low[node]
				}
			}
			if r != nil {
				r.leave()
			}
			nodes, before = still, trying
			r = g.regionOf(nodes, g.inner, g.index, w)
			size = r.sizeFor(func(node int) rootSet { return inQuestion(node).and(trying) })
		}
		g.effort.tries += trying.count()
		g.effort.open += size
		r.take(tried, g.low, trying, choice, question)
		// What is certain stays in, and what is not possible stays out.
		r.empty(found, trying)
		r.spread(found, inputs{called: g.low, ended: never}, tried, true, trying)
		same := trying
		w.take(len(nodes))
		for _, node := range nodes {
			if g.isEdit(node) {
				same = same.without(found[node].without(tried[node])).without(tried[node].without(found[node]))
			}
		}
		for _, node := range nodes {
			won[node] = won[node].or(found[node].and(same).without(once))
		}
		once, twice = once.or(same), twice.or(once.and(same))
	}
	if r != nil {
		r.leave()
	}
	g.giveUp(some.without(once), openNoSet)
	g.giveUp(twice, openSeveral)
	w.take(len(all))
	for _, node := range all {
		g.low[node] = g.low[node].or(won[node])
	}
}

// take makes the set of one choice for some proposals: what is certain, and what is chosen.
func (r *region) take(tried, low bounds, trying rootSet, choice int, question *[maxRoots][]int) {
	r.work.take(len(r.nodes))
	for _, node := range r.nodes {
		tried[node] = low[node]
	}
	chosen := func(visit func(root, c int)) {
		trying.each(func(root int) bool {
			for i, c := range question[root] {
				if choice>>i&1 != 0 {
					visit(root, c)
				}
			}
			return r.work.take(1 + len(question[root]))
		})
	}
	chosen(func(root, c int) { tried[c] = tried[c].or(only(root)) })
	chosen(func(root, c int) { r.makeWays(tried, c, only(root)) })
}

// makeWays adds the ways that a change makes, through the pools that it is in.
func (r *region) makeWays(tried bounds, node int, some rootSet) {
	of := r.of[r.index[node]]
	r.work.take(1 + of.to - of.from)
	for _, l := range r.leads[of.from:of.to] {
		if l.against || l.to >= r.routes && l.to < r.pools {
			continue
		}
		more := some
		if l.also != itself {
			more = more.and(tried[l.also])
		}
		if more = more.without(tried[l.to]); more.any() {
			tried[l.to] = tried[l.to].or(more)
			if l.to >= r.pools {
				r.makeWays(tried, l.to, more)
			}
		}
	}
}
