package fate

import (
	"container/heap"
	"slices"
)

// A region is some nodes that are worked out together: a part of several nodes, or what is in
// question for some proposals. All that leads into it from outside is known. In it the
// proposals spread from what they come in by, along each lead of the region when something new
// comes over it. What only leads to itself is so reached by nothing.

// bounds has a set of proposals for each node of the graph.
type bounds []rootSet

// inputs are what comes to the nodes from those that are known.
type inputs struct {
	called bounds // what calls for a node, but for what has to hold together
	ended  bounds // by supply: for whom it is ended
}

type region struct {
	*order
	work  *work
	nodes []int // by their places
	// inner says which nodes are in it, by node. leads are those from one to another one, and
	// of has them by the place in nodes.
	inner []bool
	leads []lead
	of    []span
	index []int32 // by node: the place in nodes
	waits []bool  // by the unit
	// units are nodes that are worked out as one, as spans of places, in the order of what leads from
	// one to another one. value has for whom they are there, and queue those that something new has
	// come to.
	units  []span
	places []int
	unitOf []int // by the place in nodes
	value  bounds
	queue  places
	// until is by the unit where the knot ends that it is in. What leads back in a knot waits in later
	// until all before it is looked at, so that the proposals go through it together. at is the unit
	// that is looked at.
	until []int
	later []int
	at    int
	// united has a change of each unit of several nodes. knots are the nodes of the units that lead
	// back to each other, and inKnots is their size.
	united  []int
	knots   [][]int
	inKnots int
	passes  int    // the most times that one spread went through a knot
	ended   bounds // by the place in nodes: what ends a supply from inside
	reads   int
}

// regionOf reads each lead of some nodes once. The nodes come in their order.
func (o *order) regionOf(nodes []int, inner []bool, index []int32, w *work) *region {
	n := len(nodes)
	r := &region{
		order: o, work: w, nodes: nodes, inner: inner, index: index, of: make([]span, n), ended: make(bounds, n),
		units: make([]span, n), places: make([]int, n), unitOf: make([]int, n), value: make(bounds, n), waits: make([]bool, n), until: make([]int, n),
	}
	for i, node := range nodes {
		inner[node], index[node] = true, int32(i)
		r.units[i], r.places[i], r.unitOf[i] = span{i, i + 1}, i, i
		r.until[i] = n
	}
	for i, node := range nodes {
		from := len(r.leads)
		w.take(1 + len(o.from(node)))
		for _, l := range o.from(node) {
			if inner[l.to] {
				r.leads = append(r.leads, l)
			}
		}
		r.of[i] = span{from, len(r.leads)}
		r.reads += o.readsOf(node)
	}
	return r
}

// leadsOf returns the leads of the node at a place to others of the region.
func (r *region) leadsOf(i int) []lead { return r.leads[r.of[i].from:r.of[i].to] }

// readsOf counts what a route or a supply reads each time.
func (o *order) readsOf(node int) int {
	n := 0
	switch {
	case o.isSupply(node):
		n = len(o.d.supplies[node-o.supplies].needs)
	case o.isRoute(node):
		for _, takers := range o.d.routes[node-o.routes].now {
			n += 1 + len(takers)
		}
	}
	return n
}

// leave makes the lists over all nodes free for another region.
func (r *region) leave() {
	for _, node := range r.nodes {
		r.inner[node] = false
	}
}

// size counts the nodes and the leads between them, and what the routes and supplies read each
// time.
func (r *region) size() int { return len(r.nodes) + len(r.leads) + r.reads }

// sizeFor is the size for each proposal of what it has of the region, all together.
func (r *region) sizeFor(some func(node int) rootSet) int {
	r.work.take(len(r.nodes) + len(r.leads))
	n := 0
	for i, node := range r.nodes {
		those := some(node)
		n += (1 + r.readsOf(node)) * those.count()
		for _, l := range r.leads[r.of[i].from:r.of[i].to] {
			n += those.and(some(l.to)).count()
		}
	}
	return n
}

// empty takes some proposals out of what is known of the nodes, for a spread that begins with nothing.
func (r *region) empty(out bounds, some rootSet) {
	r.work.take(len(r.nodes))
	for _, node := range r.nodes {
		out[node] = out[node].without(some)
	}
}

// spread works out one bound for some proposals, given what comes from outside. What out has of them
// already stays, and only what is new goes on from there. by has the changes that count for what is
// ended. Those of the region itself count only if within is set.
func (r *region) spread(out bounds, in inputs, by bounds, within bool, some rootSet) {
	r.work.take(len(r.nodes))
	r.at = -1
	clear(r.value)
	for i, node := range r.nodes {
		u := r.unitOf[i]
		r.value[u] = r.value[u].or(out[node].and(some))
		r.ended[i] = rootSet{}
	}
	if within {
		for i, node := range r.nodes {
			for _, l := range r.leads[r.of[i].from:r.of[i].to] {
				if l.against && r.isSupply(l.to) {
					r.work.take(1)
					r.ended[r.index[l.to]] = r.ended[r.index[l.to]].or(by[node])
				}
			}
		}
	}
	for i, node := range r.nodes {
		comes := in.called[node]
		switch {
		case r.isSupply(node):
			comes = r.comesAbout(node, out, in)
		case r.isRoute(node):
			comes = comes.or(r.d.standing(node-r.routes, by, func(c int) bool { return within || !r.inner[c] }, r.work))
		}
		r.add(i, comes.and(some))
	}
	passes, end := 1, 0
	for len(r.queue)+len(r.later) > 0 && !r.work.out {
		if len(r.later) > 0 && (len(r.queue) == 0 || r.queue[0] >= r.until[r.later[0]]) { // once more
			for _, u := range r.later {
				heap.Push(&r.queue, u)
			}
			r.later, passes = r.later[:0], passes+1
		}
		u := heap.Pop(&r.queue).(int)
		if r.at = u; r.until[u] != end {
			passes, end = 1, r.until[u]
		}
		if len(r.knots) > 0 {
			r.passes = max(r.passes, passes)
		}
		r.waits[u] = false
		places := r.places[r.units[u].from:r.units[u].to]
		for _, i := range places {
			out[r.nodes[i]] = out[r.nodes[i]].or(r.value[u])
		}
		for _, i := range places {
			r.work.take(1 + len(r.leadsOf(i)))
			for _, l := range r.leadsOf(i) {
				to := int(r.index[l.to])
				if l.against || r.unitOf[to] == u {
					continue
				}
				comes := r.value[u]
				switch {
				case r.isSupply(l.to):
					comes = r.comesAbout(l.to, out, in)
				case l.also != itself:
					comes = comes.and(out[l.also])
				}
				r.add(to, comes.and(some))
			}
		}
	}
	for _, u := range append(r.queue, r.later...) { // where it was broken off
		r.waits[u] = false
	}
	r.queue, r.later = r.queue[:0], r.later[:0]
}

// add brings some proposals to the node at a place, and so to all of its unit.
func (r *region) add(i int, more rootSet) {
	u := r.unitOf[i]
	if !more.without(r.value[u]).any() {
		return
	}
	r.value[u] = r.value[u].or(more)
	if r.waits[u] {
		return
	}
	if r.waits[u] = true; u < r.at {
		r.later = append(r.later, u)
	} else {
		heap.Push(&r.queue, u)
	}
}

func (g *graph) isRoute(node int) bool  { return node >= g.routes && node < g.supplies }
func (g *graph) isSupply(node int) bool { return node >= g.supplies && node < g.meetings }

// comesAbout says for whom a supply counts with what is worked out so far.
func (r *region) comesAbout(node int, out bounds, in inputs) rootSet {
	return r.counted(node, out, r.ended[r.index[node]].or(in.ended[node]), r.work)
}

// counted says for whom a supply counts: the thing comes, and all is there that names it, and
// nothing ends that.
func (g *graph) counted(node int, out bounds, ended rootSet, w *work) rootSet {
	one := &g.d.supplies[node-g.supplies]
	comes := everyRoot
	if one.route != always {
		comes = out[g.routes+one.route]
	}
	w.take(1 + len(one.needs))
	for _, c := range one.needs {
		comes = comes.and(out[c])
	}
	return comes.without(ended)
}

// places is a queue from which the first place comes first.
type places []int

func (p places) Len() int           { return len(p) }
func (p places) Less(i, j int) bool { return p[i] < p[j] }
func (p places) Swap(i, j int)      { p[i], p[j] = p[j], p[i] }
func (p *places) Push(place any)    { *p = append(*p, place.(int)) }
func (p *places) Pop() any {
	last := len(*p) - 1
	place := (*p)[last]
	*p = (*p)[:last]
	return place
}

// putInOrder puts the nodes of a part in the order in which the proposals of the batch come
// through it. The part leads back to itself by all that can ever be asked for together. What
// none of these proposals can come by does not count here, and mostly nothing leads back then.
// It says where, and not for whom, and each lead is looked at a few times. The nodes that they can
// come to are the first then, and are returned.
func (g *grouping) putInOrder(p span) []int {
	w := g.f.work
	nodes := g.nodes[p.from:p.to]
	reached := make([]bool, len(nodes))
	inside := func(node int) int {
		if at := int(g.at[node]) - 1; at >= p.from && at < p.to {
			return at - p.from
		}
		return -1
	}
	can := func(node int) bool {
		if i := inside(node); i >= 0 {
			return reached[i]
		}
		return g.high[node].any()
	}
	comes := func(node int) bool {
		if g.isRoute(node) && len(g.d.routes[node-g.routes].now) > 0 {
			return true
		}
		if !g.isSupply(node) {
			return g.intoHigh.called[node].any()
		}
		one := &g.d.supplies[node-g.supplies]
		w.take(len(one.needs))
		return (one.route == always || can(g.routes+one.route)) && !slices.ContainsFunc(one.needs, func(c int) bool { return !can(c) })
	}
	var met []int
	w.take(len(nodes))
	for i, node := range nodes {
		if comes(node) {
			reached[i], met = true, append(met, node)
		}
	}
	for k := 0; k < len(met) && w.take(1+len(g.from(met[k]))); k++ {
		for _, l := range g.from(met[k]) {
			i := inside(l.to)
			if l.against || i < 0 || reached[i] || l.also != itself && !can(l.also) || g.isSupply(l.to) && !comes(l.to) {
				continue
			}
			reached[i], met = true, append(met, l.to)
		}
	}
	if w.out {
		return nil
	}
	in, _ := g.inOrder(met, g.from, func(l lead) bool {
		return !l.against && inside(l.to) >= 0 && can(l.to) && (l.also == itself || can(l.also))
	}, w)
	for i, node := range nodes {
		if !reached[i] {
			in = append(in, node)
		}
	}
	if !w.out {
		copy(nodes, in)
		g.place(nodes, p.from)
	}
	return nodes[:len(met)]
}
