package fate

import (
	"cmp"
	"slices"
)

// What the offers of a call can make of the names of an entry is kept here as receipts: an
// entry gets a name from a source. Each says what it rests on, by the changes: which bring the
// source to the entry, which give it the name, and which end that. Whether a receipt holds
// once some changes are made is asked of holds and nowhere else.
//
// Only the names are kept that several sources give an entry, or would, and that not all of
// them give now. No other name can come twice by what is offered.

// receipt is a name that an entry gets from a source, or can get.
type receipt struct {
	meeting  int // the number of the name
	source   source
	supplies []int
	// now says that the entry gets it as the file is, and stays that nothing in the file gives
	// the source another name then.
	now, stays bool
}

// supply is one way in which a receipt comes about: a thing that reaches the entry and has
// the name. Mostly there is one. The setting that says which engine a type has comes with
// everything of the type, and several offers can give a thing one name.
type supply struct {
	receipt int
	thing   thing
	route   int   // or always
	needs   []int // the changes without which the thing does not have the name
	ends    []int // the changes after which it no longer has it
}

// always is the route of what an entry gets whatever is offered.
const always = -1

// route is how a thing reaches an entry, where that can change. There is one for all names of
// the thing.
type route struct {
	now      [][]int // those that are there, each with the changes that take it away
	by       []int   // the changes that bring the thing
	supplies []int
}

// meetingPoint is a name of an entry where sources can meet.
type meetingPoint struct {
	cell
	from, to int // its receipts, by their sources
	// movers are the changes that give what has the name now another one. Where one keeps it
	// there are none, since then nothing is gained by them.
	movers []int
}

// changeNode is a change with what rests on it.
type changeNode struct {
	ref    ref
	brings []int // routes
	names  []int // supplies that need it
	ends   []int // supplies that it ends
	takes  []int // routes of which it takes one away
	moves  []int // meeting points of which it is a mover
	ways   []partOfWay
	pools  []int
	// firstOf are the ways that it is the first of all defaults of targets for, which all do the same.
	firstOf []int
}

// receipts are those of a call.
type receipts struct {
	number     map[ref]int // of each change
	changes    []changeNode
	meetings   []meetingPoint // by entry and name
	all        []receipt      // by meeting point and source
	supplies   []supply
	routes     []route
	there      map[use][][]ref // see routesNow
	known      bool            // there is worked out
	ofDefaults []int           // the ways that the defaults of targets are
	pools      []pool
	making     []int // the changes that make a way
}

func (d *receipts) change(r ref) int {
	i, known := d.number[r]
	if !known {
		i = len(d.changes)
		d.number[r] = i
		d.changes = append(d.changes, changeNode{ref: r})
	}
	return i
}

func (d *receipts) numbers(refs []ref) []int {
	var out []int
	for _, r := range refs {
		out = append(out, d.change(r))
	}
	return out
}

// kept is what is noted of an entry while its names are judged, for keep.
type kept struct {
	entry string
	all   []taking
	now   *holdings
	asked gathering
}

// keep notes the receipts of the names of an entry that can come from several sources. The
// entries come in order, and so the names are in order.
func (w *judging) keep(entry string, all []taking, now *holdings, asked gathering) {
	if !w.f.work.take(len(asked)) {
		return
	}
	d := &w.receipts
	meetings := map[string]int{}
	for _, setting := range sortedKeys(asked) {
		from := append(slices.Clone(asked[setting]), now.by[setting]...)
		if w.f.work.take(len(from)); slices.ContainsFunc(from, func(s source) bool { return !s.is(from[0]) }) {
			meetings[setting] = len(d.meetings)
			d.meetings = append(d.meetings, meetingPoint{cell: cell{entry, setting}})
		}
	}
	if len(meetings) == 0 {
		return
	}
	if !d.known {
		d.there, d.known = w.routesNow(), true
	}

	type coming struct {
		meeting int
		source  source
		thing   thing
		now     bool
		needs   []ref
	}
	var here []coming
	for _, setting := range sortedKeys(meetings) {
		for _, one := range now.by[setting] {
			for _, s := range now.suppliers(setting, one) {
				here = append(here, coming{meetings[setting], s, s.thing(), true, nil})
			}
		}
	}
	for _, t := range all {
		if i, there := meetings[t.setting]; there && t.from != later && t.from != gotAlready {
			here = append(here, coming{i, t.source, t.thing, false, t.needs})
		}
	}
	if !w.f.work.take(len(meetings) + len(all) + len(here)) {
		return
	}
	slices.SortStableFunc(here, func(a, b coming) int {
		return cmp.Or(cmp.Compare(a.meeting, b.meeting), compareSources(a.source, b.source))
	})
	routes := map[thing]int{}
	for i, c := range here {
		m := &d.meetings[c.meeting]
		if i == 0 || here[i-1].meeting != c.meeting {
			m.from = len(d.all)
		}
		if i == 0 || here[i-1].meeting != c.meeting || !here[i-1].source.is(c.source) {
			d.all = append(d.all, receipt{meeting: c.meeting, source: c.source, now: c.now})
			m.to = len(d.all)
		}
		if one := &d.all[len(d.all)-1]; one.source.section != "selector" || !one.now {
			w.supplied(entry, c.source, c.thing, c.needs, routes)
		} else if c.now {
			one.supplies = append(one.supplies, len(d.supplies))
			d.supplies = append(d.supplies, supply{receipt: len(d.all) - 1, thing: c.thing, route: always})
		}
		if c.now {
			w.movedBy(c.source, c.meeting)
		}
		if w.f.work.out {
			return
		}
	}
}

// supplied adds a way for the last receipt to come about. Several can give the one region, each
// as a source with a thing of its own.
func (w *judging) supplied(entry string, from source, t thing, needs []ref, routes map[thing]int) {
	d := &w.receipts
	s := supply{receipt: len(d.all) - 1, thing: t, needs: d.numbers(needs), ends: d.numbers(w.gone[t])}
	if len(needs) == 0 {
		s.ends = append(s.ends, d.numbers(w.leavers(from, d.meetings[d.all[s.receipt].meeting].setting))...)
	}
	number := len(d.supplies)
	i, known := routes[t]
	if !known {
		i = w.routeOf(use{entry, t.id})
		routes[t] = i
	}
	if s.route = i; i != always {
		d.routes[i].supplies = append(d.routes[i].supplies, number)
	}
	for _, c := range s.ends {
		d.changes[c].ends = append(d.changes[c].ends, number)
	}
	for _, c := range s.needs {
		d.changes[c].names = append(d.changes[c].names, number)
	}
	d.supplies = append(d.supplies, s)
	d.all[s.receipt].supplies = append(d.all[s.receipt].supplies, number)
	w.f.work.take(1 + len(s.needs) + len(s.ends))
}

// routeOf returns the number of a route that can change, or always.
func (w *judging) routeOf(u use) int {
	d, uses := &w.receipts, w.f.uses()
	there, canGo := d.there[u]
	if uses.gets(u.entry, u.id) && !canGo || u.id == "" { // what a target gives comes on no route
		return always
	}
	r := route{by: append(d.numbers(w.links[u.entry][u.id]), d.numbers(w.kept[u])...)}
	for _, takers := range there {
		by := d.numbers(takers)
		r.now = append(r.now, by)
		for _, c := range by {
			d.changes[c].takes = append(d.changes[c].takes, len(d.routes))
		}
		w.f.work.take(1 + len(takers))
	}
	w.f.work.take(1 + len(r.by))
	for _, c := range r.by {
		d.changes[c].brings = append(d.changes[c].brings, len(d.routes))
	}
	d.routes = append(d.routes, r)
	return len(d.routes) - 1
}

// movedBy notes who moves what has a name now, for the last receipt and one that gives it.
func (w *judging) movedBy(from source, meeting int) {
	d := &w.receipts
	one, m := &d.all[len(d.all)-1], &d.meetings[meeting]
	leavers := w.leavers(from, m.setting)
	one.stays = one.stays || len(leavers) == 0
	m.movers = append(m.movers, d.numbers(leavers)...)
	w.f.work.take(1 + len(leavers))
}

// settle completes the receipts once all entries are judged.
func (w *judging) settleReceipts() {
	d := &w.receipts
	if !w.f.work.take(len(d.meetings) + len(d.all)) {
		return
	}
	for i := range d.meetings {
		m := &d.meetings[i]
		if slices.ContainsFunc(d.all[m.from:m.to], func(one receipt) bool { return one.stays }) {
			m.movers = nil
			continue
		}
		slices.Sort(m.movers)
		m.movers = slices.Compact(m.movers)
		for _, c := range m.movers {
			d.changes[c].moves = append(d.changes[c].moves, i)
		}
	}
	for i := range len(d.changes) {
		if r := d.changes[i].ref; r.finding < 0 {
			w.settleWay(i, w.ways[-r.finding-1])
		}
	}
	w.settleDefaults()
	w.settleMakers()
}
