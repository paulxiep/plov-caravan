package fate

import "slices"

// The changes that can depend on each other are one graph. A change calls for another one where
// it gives an entry a name that something there has now, and the other one gives that a new
// name. And it takes the reason for one away where it ends what that one is called for by.
// Both kinds are put in one order here, so that a change is worked out when all is known that it
// depends on. What leads back to itself is a part of several nodes. Whether it does so in a
// group is another question: see decide_ring.go.
//
// The routes, the ways in which receipts come about and the names are nodes as well. So many
// that give a name and many that move what has it meet in one node, and are no pairs.

// graph numbers the nodes: first the changes, then the routes, the supplies, the meeting points
// and the pools of decide_ways.go.
type graph struct {
	d                                 *receipts
	routes, supplies, meetings, pools int // where they begin
	size                              int
}

func (d *receipts) graph() graph {
	g := graph{d: d, routes: len(d.changes)}
	g.supplies = g.routes + len(d.routes)
	g.meetings = g.supplies + len(d.supplies)
	g.pools = g.meetings + len(d.meetings)
	g.size = g.pools + len(d.pools)
	return g
}

// isEdit says whether a node is a change that an offer or some words ask for.
func (g *graph) isEdit(node int) bool { return node < g.routes && g.d.changes[node].ref.finding >= 0 }

// lead is one dependence, to the node that depends.
type lead struct {
	to int
	// against: what depends is taken away by it. What an entry gets already leads to nothing.
	against bool
	// also has to be there too for a way that takes two changes, or itself.
	also int
}

// leads adds all that depends on a node, each once for each place where it is kept.
func (g *graph) leads(out []lead, node int) []lead {
	d := g.d
	each := func(first int, of []int, against bool) {
		for _, i := range of {
			if first != g.supplies || !d.all[d.supplies[i].receipt].now {
				out = append(out, lead{first + i, against, itself})
			}
		}
	}
	switch {
	case node < g.routes:
		c := &d.changes[node]
		each(g.routes, c.brings, false)
		each(g.supplies, c.names, false)
		each(g.supplies, c.ends, true)
		each(g.routes, c.takes, true)
		each(g.pools, c.pools, false)
		for _, part := range c.ways {
			out = append(out, lead{part.way, false, part.also})
		}
	case node < g.supplies:
		each(g.supplies, d.routes[node-g.routes].supplies, false)
	case node < g.meetings:
		if m := d.all[d.supplies[node-g.supplies].receipt].meeting; len(d.meetings[m].movers) > 0 {
			out = append(out, lead{g.meetings + m, false, itself})
		}
	case node < g.pools:
		each(0, d.meetings[node-g.meetings].movers, false)
	default:
		p := &d.pools[node-g.pools]
		each(g.pools, p.into, false)
		each(0, p.ways, false)
	}
	return out
}

// kind says how a part of the order is worked out.
type kind uint8

const (
	// plain: one node, which does not depend on itself.
	isPlain kind = iota
	// isRing: the nodes call for each other, and none takes a reason of another one away.
	isRing
	// isMixed: one of them does.
	isMixed
)

// span is a row of places in the order.
type span struct{ from, to int }

type stretch struct {
	span
	kind kind
}

// order has all that some changes can lead to, part by part, with what a part depends on
// before it.
type order struct {
	graph
	nodes []int
	parts []stretch
	leads []lead
	of    []span  // by node: where its leads are
	at    []int32 // by node: its place from 1 on, or 0
	part  []int32 // by node
	turn  []int   // by node: see inOrder
}

func newOrder(g graph) *order {
	return &order{graph: g, of: make([]span, g.size), at: make([]int32, g.size), part: make([]int32, g.size), turn: make([]int, g.size)}
}

func (o *order) from(node int) []lead { return o.leads[o.of[node].from:o.of[node].to] }

// arrange puts in order what some changes can lead to, and looks at each lead once.
func (o *order) arrange(roots []int, w *work) {
	for _, node := range o.nodes {
		o.at[node], o.of[node] = 0, span{}
	}
	o.nodes, o.parts, o.leads = o.nodes[:0], o.parts[:0], o.leads[:0]
	nodes, parts := o.inOrder(roots, func(node int) []lead {
		from := len(o.leads)
		o.leads = o.graph.leads(o.leads, node)
		o.of[node] = span{from, len(o.leads)}
		return o.leads[from:]
	}, func(lead) bool { return true }, w)
	for i, p := range parts {
		o.place(nodes[p.from:p.to], len(o.nodes))
		for _, node := range nodes[p.from:p.to] {
			o.part[node] = int32(i)
		}
		o.nodes = append(o.nodes, nodes[p.from:p.to]...)
		o.parts = append(o.parts, stretch{span: p})
	}
	o.classify(w)
}

func (o *order) place(nodes []int, first int) {
	for i, node := range nodes {
		o.at[node] = int32(first + i + 1)
	}
}

// inOrder returns some nodes and all that the leads that count bring from there, in parts, and
// what a part depends on before it. A part is complete when nothing in it leads back to before
// it. In one of several nodes these come as they are met, so that most leads go on in it.
func (o *order) inOrder(starts []int, from func(node int) []lead, counts func(l lead) bool, w *work) (nodes []int, parts []span) {
	type visit struct{ node, back, turn int }
	var way []visit
	var next [][]lead // by the way: the leads that are not looked at
	var open []int    // nodes whose part is not complete
	turns, left := 0, map[int]int{}
	enter := func(node int) {
		leads := from(node)
		w.take(1 + len(leads))
		turns++
		o.turn[node] = turns
		open, way, next = append(open, node), append(way, visit{node, turns, turns}), append(next, leads)
	}
	for _, start := range starts {
		if o.turn[start] != 0 {
			continue
		}
		enter(start)
		for len(way) > 0 && !w.out {
			i := len(way) - 1
			if len(next[i]) > 0 {
				l := next[i][0]
				next[i] = next[i][1:]
				if !counts(l) {
					continue
				}
				if turn := o.turn[l.to]; turn == 0 {
					enter(l.to)
				} else if turn > 0 {
					way[i].back = min(way[i].back, turn)
				}
				continue
			}
			done := way[i]
			way, next = way[:i], next[:i]
			left[done.node] = len(left)
			if i > 0 {
				way[i-1].back = min(way[i-1].back, done.back)
			}
			if done.back < done.turn {
				continue
			}
			first := len(open) - 1
			for open[first] != done.node {
				first--
			}
			part := open[first:]
			slices.SortFunc(part, func(a, b int) int { return left[a] - left[b] })
			for _, node := range part {
				o.turn[node] = -1
			}
			parts = append(parts, span{len(nodes), len(nodes) + len(part)})
			nodes, open = append(nodes, part...), open[:first]
		}
	}
	for _, some := range [][]int{nodes, open} {
		for _, node := range some {
			o.turn[node] = 0
		}
	}
	slices.Reverse(nodes)
	slices.Reverse(parts)
	for i, p := range parts {
		parts[i] = span{len(nodes) - p.to, len(nodes) - p.from}
	}
	return nodes, parts
}

func (o *order) classify(w *work) {
	for i := range o.parts {
		p := &o.parts[i]
		if p.to-p.from == 1 { // no node leads to itself at once
			continue
		}
		p.kind = isRing
		for _, node := range o.nodes[p.from:p.to] {
			w.take(1 + len(o.from(node)))
			if slices.ContainsFunc(o.from(node), func(l lead) bool { return l.against && int(o.part[l.to]) == i }) {
				p.kind = isMixed
			}
		}
	}
}
