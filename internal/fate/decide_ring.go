package fate

import "container/heap"

// A group has a ring in it where some of its changes call for each other, under the group and
// not only as far as the findings can. Changes that are worked out as one do. Beside these a
// ring can only be in a knot, and is looked for there among the leads that are left in the
// group: both ends are there, and with them all that the lead takes. What leads to nothing in
// the knot is in no ring, and is taken out for all proposals of the batch at once, until nothing
// more goes. Whoever has something left then has a ring.

// inRing returns the proposals that have a ring in their groups. live has for each supply for
// whom it holds.
func (g *grouping) inRing(live []rootSet) rootSet {
	var out rootSet
	g.f.work.take(len(g.united))
	for _, c := range g.united {
		out = out.or(g.inGroup[c])
	}
	there := func(node int) rootSet {
		switch {
		case node < g.routes:
			return g.inGroup[node]
		case g.isSupply(node):
			return live[node-g.supplies]
		}
		return g.high[node] // it only has what leads to it lead on
	}
	for _, knot := range g.knots {
		r := g.regionOf(knot, g.inner, g.index, g.f.work)
		out = out.or(r.leadingOn(func(from int, l lead) rootSet {
			both := there(from).and(there(l.to))
			if l.also != itself {
				both = both.and(g.inGroup[l.also])
			}
			return both
		}))
		r.leave()
	}
	return out
}

// leadingOn returns for whom nodes of a region are left when what leads to nothing is taken
// out. The last nodes come first, and one is looked at again when something that it leads to
// has gone. left says for whom a lead is there.
func (r *region) leadingOn(left func(from int, l lead) rootSet) rootSet {
	last := len(r.nodes) - 1
	on, before, waits := make([]rootSet, last+1), make([][]int, last+1), make([]bool, last+1)
	queue := make(places, last+1) // counted from the last node
	r.work.take(len(r.nodes) + len(r.leads))
	for i := range r.nodes {
		on[i], waits[i], queue[i] = everyRoot, true, i
		for _, l := range r.leadsOf(i) {
			if !l.against {
				before[r.index[l.to]] = append(before[r.index[l.to]], i)
			}
		}
	}
	for len(queue) > 0 && !r.work.out {
		i := last - heap.Pop(&queue).(int)
		waits[i] = false
		var leads rootSet
		r.work.take(1 + len(r.leadsOf(i)))
		for _, l := range r.leadsOf(i) {
			if !l.against {
				leads = leads.or(left(r.nodes[i], l).and(on[r.index[l.to]]))
			}
		}
		if !on[i].without(leads).any() {
			continue
		}
		on[i] = on[i].and(leads)
		r.work.take(len(before[i]))
		for _, k := range before[i] {
			if !waits[k] && on[k].any() {
				waits[k] = true
				heap.Push(&queue, last-k)
			}
		}
	}
	var out rootSet
	for _, those := range on {
		out = out.or(those)
	}
	return out
}
