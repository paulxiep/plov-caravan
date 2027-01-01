package fate

import "slices"

// Whether an entry gets a name once the changes of a group are made, and no others, is worked
// out here: the thing reaches the entry, it has the name, and nothing ends that. It is done
// once for each route and each receipt of the names that the groups of a batch have a part in,
// and what is found is kept for the rest of the batch.

// holding is what holds under the groups of a batch.
type holding struct {
	routes []reaching // by route
	live   []rootSet  // by supply
	held   []rootSet  // by receipt
	gives  []rootSet  // by meeting point: those that have a part in something that holds there
	// near are the meeting points of what the groups have a part in, or would have with one more
	// change.
	near   []int
	isNear []bool
	isSeen []bool // by route
	seen   []int
	// partOf has for each node the proposals that it is, or that are one of what makes a way.
	partOf bounds
}

// reaching is for whom a thing reaches an entry.
type reaching struct {
	known           bool
	brought, stands rootSet
	left            tree // for each route that is there now, for whom it is left
	partOf          rootSet
}

func (g *graph) holding() *holding {
	d := g.d
	return &holding{
		routes: make([]reaching, len(d.routes)), live: make([]rootSet, len(d.supplies)), held: make([]rootSet, len(d.all)),
		gives: make([]rootSet, len(d.meetings)), isNear: make([]bool, len(d.meetings)), isSeen: make([]bool, len(d.routes)),
		partOf: make(bounds, g.size),
	}
}

// forget makes room for the next batch. nodes are those of the last one.
func (h *holding) forget(d *receipts, nodes []int) {
	for _, m := range h.near {
		h.isNear[m], h.gives[m] = false, rootSet{}
		for i := d.meetings[m].from; i < d.meetings[m].to; i++ {
			h.held[i] = rootSet{}
			for _, s := range d.all[i].supplies {
				h.live[s] = rootSet{}
			}
		}
	}
	for _, r := range h.seen {
		h.isSeen[r], h.routes[r] = false, reaching{}
	}
	for _, node := range nodes {
		h.partOf[node] = rootSet{}
	}
	h.near, h.seen = h.near[:0], h.seen[:0]
}

// hold works all of it out.
func (o *outcome) hold() {
	o.shareParts()
	for _, c := range o.members {
		of := &o.d.changes[c]
		if !o.f.work.take(1 + len(of.brings) + len(of.names) + len(of.ways)) {
			return
		}
		for _, r := range of.brings {
			if o.reach(r); !o.isSeen[r] {
				o.isSeen[r] = true
				o.comeNear(o.d.routes[r].supplies)
			}
		}
		o.comeNear(of.names)
		for _, part := range of.ways { // one more change can make it
			o.comeNear(o.d.changes[part.way].names)
		}
	}
	slices.Sort(o.near)
	for _, m := range o.near {
		at := &o.d.meetings[m]
		for i := at.from; i < at.to; i++ {
			if !o.f.work.take(1) {
				return
			}
			o.effort.nodes++ // a receipt is no node of the order
			for _, s := range o.d.all[i].supplies {
				one := &o.d.supplies[s]
				o.live[s] = o.holds(s)
				o.held[i] = o.held[i].or(o.live[s])
				var of rootSet
				for _, c := range one.needs {
					of = of.or(o.partOf[c])
				}
				o.countSupply(s)
				if one.route != always {
					of = of.or(o.reach(one.route).partOf)
				}
				o.gives[m] = o.gives[m].or(of.and(o.live[s]))
			}
		}
	}
}

// countSupply and countRoute count what the order does not have: what a change that none of the
// batch leads to does, and what rests on what is there now.
func (o *outcome) countSupply(s int) {
	one := &o.d.supplies[s]
	if o.at[o.supplies+s] == 0 {
		o.effort.nodes++
	}
	now := o.d.all[one.receipt].now
	for _, changes := range [][]int{one.needs, one.ends} {
		for _, c := range changes {
			if now || o.at[c] == 0 {
				o.effort.deps++
			}
		}
	}
}

func (o *outcome) countRoute(i int) {
	r := &o.d.routes[i]
	if o.at[o.order.routes+i] == 0 {
		o.effort.nodes, o.effort.deps = o.effort.nodes+1, o.effort.deps+len(r.supplies)
	}
	for _, changes := range append([][]int{r.by}, r.now...) {
		for _, c := range changes {
			if o.at[c] == 0 {
				o.effort.deps++
			}
		}
	}
}

func (r *route) size() int {
	n := 1 + len(r.by) + len(r.now)
	for _, takers := range r.now {
		n += len(takers)
	}
	return n
}

func (o *outcome) comeNear(supplies []int) {
	o.f.work.take(len(supplies))
	for _, s := range supplies {
		if m := o.d.all[o.d.supplies[s].receipt].meeting; !o.isNear[m] {
			o.isNear[m] = true
			o.near = append(o.near, m)
		}
	}
}

// shareParts gives the proposals to the ways that they are one of.
func (o *outcome) shareParts() {
	for i, c := range o.roots {
		o.partOf[c] = o.partOf[c].or(only(i))
	}
	give := func(node int) {
		o.f.work.take(1 + len(o.from(node)))
		for _, l := range o.from(node) {
			if !l.against && (l.to < o.order.routes || l.to >= o.pools) {
				o.partOf[l.to] = o.partOf[l.to].or(o.partOf[node])
			}
		}
	}
	var pools []int
	o.f.work.take(len(o.nodes))
	for _, node := range o.nodes {
		if node >= o.pools {
			pools = append(pools, node)
		}
	}
	for _, c := range o.roots {
		give(c)
	}
	slices.Sort(pools)
	for _, node := range slices.Backward(pools) { // the one that a pool is in has a lower number
		give(node)
	}
}

// reach says for whom a thing reaches an entry.
func (o *outcome) reach(route int) *reaching {
	is := &o.routes[route]
	if is.known {
		return is
	}
	r := &o.d.routes[route]
	o.f.work.take(r.size())
	is.known = true
	o.countRoute(route)
	o.seen = append(o.seen, route)
	for _, c := range r.by {
		is.brought, is.partOf = is.brought.or(o.inGroup[c]), is.partOf.or(o.partOf[c])
	}
	left := make([]rootSet, len(r.now))
	for i, takers := range r.now {
		left[i] = everyRoot
		for _, c := range takers {
			left[i] = left[i].without(o.inGroup[c])
		}
		is.stands = is.stands.or(left[i])
	}
	is.left.over(left)
	return is
}

// comes says for whom the thing of a supply reaches the entry.
func (o *outcome) comes(one *supply) rootSet {
	if one.route == always {
		return everyRoot
	}
	is := o.reach(one.route)
	return is.brought.or(is.stands)
}

// holds says for whom an entry gets a name in one way.
func (o *outcome) holds(s int) rootSet {
	one := &o.d.supplies[s]
	o.f.work.take(1 + len(one.needs) + len(one.ends))
	out := o.comes(one)
	for _, c := range one.needs {
		out = out.and(o.inGroup[c])
	}
	for _, c := range one.ends {
		out = out.without(o.inGroup[c])
	}
	return out
}

// standing says for whom a route that is there now is left, when the changes of by are made
// that count, or all of them.
func (d *receipts) standing(route int, by bounds, counts func(change int) bool, w *work) rootSet {
	var out rootSet
	w.take(1)
	for _, takers := range d.routes[route].now {
		w.take(1 + len(takers))
		left := everyRoot
		for _, c := range takers {
			if counts == nil || counts(c) {
				left = left.without(by[c])
			}
		}
		out = out.or(left)
	}
	return out
}
