package fate

import (
	"cmp"
	"slices"
)

// A change that is none of a group can give an entry a name twice together with the group,
// where neither does so alone. It is looked for here at the names that the group has a part
// in: with the change made as well two sources both give the name, and those two do not under
// the group alone, nor under the change alone. One of the two needs the change.
//
// At any other name the group only takes away. What holds there with the change does so under
// the change alone as well.
//
// Which of several is told first goes by the names, by the source that needs the change, and
// by what the change does, and not by the numbers of the findings: a file that states its
// version has them in another order.

// lookout is what is looked for beside the groups of a batch.
type lookout struct {
	asked     func(ref) bool
	ofFinding map[int]rootSet // the proposals of each finding
	left      rootSet         // those for which nothing is found yet
	makers    *makers         // once it is asked for
	site      site
}

// site is a name that is looked at. rows are the ways in which its receipts come about, one
// receipt after the other, and first has where those of each begin.
type site struct {
	*meetingPoint
	rows  []int
	first []int
	nows  map[int]int // by receipt: how many of its supplies are there now, once it is asked for
	live  tree        // by row
	// stayed and made have for each receipt for whom it holds under their groups: those that hold
	// now as well, and the others.
	stayed, made tree
}

// part is what one change does to a way in which a receipt comes about.
type part struct {
	by      int
	receipt int
	row     int
	does    does
	route   int  // which of those that are there now it takes away
	alone   bool // it does not need the group for that
}

type does uint8

const (
	gives does = iota
	bringsIt
	ends
	takes
)

// addition is one change at a name, or several that do the same there, with all its parts.
type addition struct {
	*asOne
	parts   []part
	altered []altered // once it is looked at
	known   bool
}

// altered is a receipt that a change has a part in: for whom it holds under the group with
// that, for whom of them what is there already gets the name by it, and whether it holds under
// the change alone.
type altered struct {
	receipt     int
	both, named rootSet
	alone       bool
}

// lookBeside looks at one name.
func (o *outcome) lookBeside(m int) {
	if !o.left.any() || o.f.work.out {
		return
	}
	at := &o.d.meetings[m]
	o.site.rows, o.site.first = o.site.rows[:0], o.site.first[:0]
	o.site.meetingPoint, o.site.nows = at, map[int]int{}
	for i := at.from; i < at.to; i++ {
		o.site.first = append(o.site.first, len(o.site.rows))
		o.site.rows = append(o.site.rows, o.d.all[i].supplies...)
	}
	o.site.first = append(o.site.first, len(o.site.rows))
	all := o.additions(o.partsAt(at))
	type use struct{ receipt, by int }
	var uses []use // what can make a receipt hold
	for k := range all {
		for _, p := range all[k].parts {
			if n := len(uses); p.does <= bringsIt && (n == 0 || uses[n-1] != use{p.receipt, k}) {
				uses = append(uses, use{p.receipt, k})
			}
		}
	}
	if len(uses) == 0 {
		return
	}
	slices.SortFunc(uses, func(a, b use) int { return cmp.Or(cmp.Compare(a.receipt, b.receipt), cmp.Compare(a.by, b.by)) })
	uses = slices.Compact(uses)
	o.plant()
	for from, to := 0, 0; from < len(uses) && o.left.any() && !o.f.work.out; from = to {
		var of []*addition
		for to = from; to < len(uses) && uses[to].receipt == uses[from].receipt; to++ {
			of = append(of, all[uses[to].by])
		}
		for _, does := range []does{gives, bringsIt} {
			o.pairs(uses[from].receipt, does, of)
		}
	}
}

// partsAt returns what each change does at a name, one change after the other.
func (o *outcome) partsAt(at *meetingPoint) []part {
	var out []part
	for i := at.from; i < at.to; i++ {
		for k, s := range o.d.all[i].supplies {
			row := o.site.first[i-at.from] + k
			add := func(changes []int, what does, route int) {
				o.f.work.take(1 + len(changes))
				for _, c := range changes {
					out = append(out, part{by: c, receipt: i, row: row, does: what, route: route})
				}
			}
			one := &o.d.supplies[s]
			add(one.needs, gives, 0)
			add(one.ends, ends, 0)
			if one.route == always {
				continue
			}
			add(o.d.routes[one.route].by, bringsIt, 0)
			for route, takers := range o.d.routes[one.route].now {
				add(takers, takes, route)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b part) int { return cmp.Compare(a.by, b.by) })
	return out
}

// additions returns what can be made beside the groups that has a part in a name.
func (o *outcome) additions(parts []part) []*addition {
	var out []*addition
	of := map[int]*addition{} // by the number of those that are alike
	add := func(to *addition, some []part, alone bool) {
		o.f.work.take(len(some))
		for _, p := range some {
			p.alone = alone
			to.parts = append(to.parts, p)
		}
	}
	for from, to := 0, 0; from < len(parts) && !o.f.work.out; from = to {
		for to = from; to < len(parts) && parts[to].by == parts[from].by; to++ {
		}
		c := parts[from].by
		is := &o.d.changes[c]
		if o.isEdit(c) && !is.maker() {
			e := o.elementOf(is.ref, everyRoot.without(o.inGroup[c]))
			if e.some.and(o.left).any() {
				one := &addition{asOne: &asOne{elements: []element{e}, some: e.some}}
				add(one, parts[from:to], true)
				out = append(out, one)
			}
			continue
		}
		makers := o.makersOf()
		o.f.work.take(1 + len(makers.by[c]))
		for _, number := range makers.by[c] {
			who := makers.all[number]
			if !who.some.and(o.left).any() {
				continue
			}
			if of[number] == nil {
				of[number] = &addition{asOne: who}
				out = append(out, of[number])
			}
			_, alone := slices.BinarySearch(who.ways, c)
			add(of[number], parts[from:to], alone || c == who.itself)
		}
	}
	for _, one := range of {
		slices.SortStableFunc(one.parts, func(a, b part) int { return cmp.Compare(a.row, b.row) })
	}
	return out
}
