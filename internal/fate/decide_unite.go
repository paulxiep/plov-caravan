package fate

import "slices"

// Nodes that lead to each other whatever else holds are there for the same proposals, and so
// are worked out as one. After that mostly nothing leads back, and each of these units is
// looked at once. Where a condition is on the way back a proposal can come by after another
// one, and what is there is looked at again for it: such units are a knot.

// unite makes units of the nodes of a region. shut says of a supply that something from outside
// ends it for some proposal, and there that a node outside is there for one.
func (r *region) unite(shut, there func(node int) bool) {
	closed := make([]bool, len(r.nodes)) // by the place: supplies that hold for some only
	r.work.take(len(r.nodes) + len(r.leads))
	for i, node := range r.nodes {
		closed[i] = closed[i] || r.isSupply(node) && (shut(node) || !r.hasOneCondition(node))
		for _, l := range r.leadsOf(i) {
			if l.against {
				closed[r.index[l.to]] = true
			}
		}
	}
	nodes, units := r.inOrder(r.nodes, func(node int) []lead { return r.leadsOf(int(r.index[node])) }, func(l lead) bool {
		return !l.against && l.also == itself && !closed[r.index[l.to]]
	}, r.work)
	if r.work.out {
		return
	}
	// The units are put in order by all that leads from one to another one, each by its first node.
	first := make([]int, len(r.nodes)) // by the place
	of := map[int]int{}                // by the first node: the unit
	var starts []int
	for u, unit := range units {
		of[nodes[unit.from]] = u
		for _, node := range nodes[unit.from:unit.to] {
			first[r.index[node]] = nodes[unit.from]
		}
		if unit.to > unit.from+1 {
			r.united = append(r.united, nodes[unit.from+slices.IndexFunc(nodes[unit.from:unit.to], func(node int) bool { return node < r.routes })])
		}
	}
	for i, node := range r.nodes {
		if first[i] == node {
			starts = append(starts, node)
		}
	}
	leads := make([][]lead, len(units))
	r.work.take(len(r.nodes) + len(r.leads))
	for u, unit := range units {
		for _, node := range nodes[unit.from:unit.to] {
			for _, l := range r.leadsOf(int(r.index[node])) {
				if to := first[r.index[l.to]]; to != nodes[unit.from] && !l.against && (l.also == itself || r.inner[l.also] || there(l.also)) {
					leads[u] = append(leads[u], lead{to: to, also: itself})
				}
			}
		}
	}
	inTurn, knots := r.inOrder(starts, func(node int) []lead { return leads[of[node]] }, func(lead) bool { return true }, r.work)
	if r.work.out {
		return
	}
	r.units, r.places = r.units[:0], r.places[:0]
	for _, knot := range knots {
		from, since := len(r.places), len(r.units)
		for _, start := range inTurn[knot.from:knot.to] {
			unit := units[of[start]]
			at := len(r.places)
			for _, node := range nodes[unit.from:unit.to] {
				i := int(r.index[node])
				r.unitOf[i] = len(r.units)
				r.places = append(r.places, i)
			}
			r.units = append(r.units, span{at, len(r.places)})
		}
		for u := since; u < len(r.units); u++ {
			r.until[u] = len(r.units)
		}
		if knot.to > knot.from+1 {
			var in []int
			for _, i := range r.places[from:] {
				in = append(in, r.nodes[i])
				r.inKnots += 1 + r.readsOf(r.nodes[i]) + len(r.leadsOf(i))
			}
			r.knots = append(r.knots, in)
		}
	}
}

// hasOneCondition says whether a supply holds whenever one node is there, but for what ends it.
func (g *graph) hasOneCondition(node int) bool {
	one := &g.d.supplies[node-g.supplies]
	n := len(one.needs)
	if one.route != always {
		n++
	}
	return n == 1
}
