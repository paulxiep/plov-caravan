package fate

import (
	"cmp"
	"encoding/binary"
	"slices"
)

// noOne is after every receipt.
const noOne = int(^uint(0) >> 1)

// plant makes it known where a name has what holds under the groups.
func (o *outcome) plant() {
	s := &o.site
	n := s.to - s.from
	o.f.work.take(4*n + 2*len(s.rows))
	stayed, made, live := make([]rootSet, n), make([]rootSet, n), make([]rootSet, len(s.rows))
	for i := range n {
		if o.d.all[s.from+i].now {
			stayed[i] = o.held[s.from+i]
		} else {
			made[i] = o.held[s.from+i]
		}
	}
	for row, supply := range s.rows {
		live[row] = o.live[supply]
	}
	s.stayed.over(stayed)
	s.made.over(made)
	s.live.over(live)
}

// look works out what a change makes of the receipts that it has a part in.
func (o *outcome) look(a *addition) {
	if a.known {
		return
	}
	a.known = true
	for from, to := 0, 0; from < len(a.parts) && !o.f.work.out; from = to {
		is := altered{receipt: a.parts[from].receipt}
		k := is.receipt - o.site.from
		var rows []int
		nows := 0 // what holds now and is left alone
		if o.d.all[is.receipt].now {
			nows = o.nows(k)
		}
		for ; to < len(a.parts) && a.parts[to].receipt == is.receipt; from = to {
			for to = from; to < len(a.parts) && a.parts[to].row == a.parts[from].row; to++ {
			}
			row := a.parts[from].row
			one := &o.d.supplies[o.site.rows[row]]
			rows = append(rows, row)
			both, named, alone := o.under(one, a.parts[from:to])
			is.both, is.named, is.alone = is.both.or(both), is.named.or(named), is.alone || alone
			if o.isNow(one) {
				nows--
			}
		}
		is.alone = is.alone || nows > 0
		is.both = is.both.or(o.site.live.but(rows, o.site.first[k], o.site.first[k+1], o.f.work))
		a.altered = append(a.altered, is)
	}
}

// isNow says whether a supply is there in the file as it is.
func (o *outcome) isNow(one *supply) bool {
	return len(one.needs) == 0 && (one.route == always || len(o.d.routes[one.route].now) > 0)
}

// nows counts the supplies of a receipt that are there now.
func (o *outcome) nows(k int) int {
	if n, known := o.site.nows[k]; known {
		return n
	}
	n := 0
	rows := o.site.rows[o.site.first[k]:o.site.first[k+1]]
	o.f.work.take(len(rows))
	for _, s := range rows {
		if o.isNow(&o.d.supplies[s]) {
			n++
		}
	}
	o.site.nows[k] = n
	return n
}

// under says for whom a supply holds under the group and a change that does something to it, for
// whom of them the change gives a name to what comes already, and whether the supply holds under
// the change alone.
func (o *outcome) under(one *supply, parts []part) (both, named rootSet, alone bool) {
	o.f.work.take(1 + len(parts) + len(one.needs) + len(one.ends))
	does := func(what does, also func(p part) bool) (any, itself bool) {
		for _, p := range parts {
			if p.does == what && also(p) {
				any, itself = true, itself || p.alone
			}
		}
		return any, itself
	}
	each := func(part) bool { return true }
	comes, reaches := o.comes(one), one.route == always
	both = everyRoot
	if one.route != always {
		var taken, takenAlone []int
		for _, p := range parts {
			if p.does == takes {
				if taken = append(taken, p.route); p.alone {
					takenAlone = append(takenAlone, p.route)
				}
			}
		}
		is, now := o.reach(one.route), len(o.d.routes[one.route].now)
		slices.Sort(taken)
		slices.Sort(takenAlone)
		both = is.brought.or(is.left.but(slices.Compact(taken), 0, now, o.f.work))
		reaches = now > len(slices.Compact(takenAlone))
		if brings, itself := does(bringsIt, each); brings {
			both, reaches = everyRoot, reaches || itself
		}
	}
	alone = reaches
	for _, c := range one.needs {
		if gives, itself := does(gives, func(p part) bool { return p.by == c }); !gives {
			both, alone = both.and(o.inGroup[c]), false
		} else {
			alone = alone && itself
		}
	}
	for _, c := range one.ends {
		both = both.without(o.inGroup[c])
	}
	if gone, itself := does(ends, each); gone {
		both, alone = rootSet{}, alone && !itself
	}
	if gives, _ := does(gives, each); gives {
		named = both.and(comes)
	}
	return both, named, alone
}

// sort is what is the same at a name for several changes: what each of them does there.
func (a *addition) sort() string {
	if len(a.altered) == 1 { // then only whether it is enough alone counts
		if a.altered[0].alone {
			return "alone"
		}
		return ""
	}
	out := make([]byte, 0, 8*len(a.parts))
	for _, p := range a.parts {
		out = binary.AppendUvarint(out, uint64(p.row))
		out = binary.AppendUvarint(out, uint64(p.route))
		out = append(out, byte(p.does)<<1)
		if p.alone {
			out[len(out)-1]++
		}
		if p.does == gives {
			out = binary.AppendUvarint(out, uint64(p.by))
		}
	}
	return string(out) + "."
}

// pairs notes for whom one receipt needs one of some changes that all do the same, and gives a
// name together with another source then. The first other source counts, and of the changes that
// have that one the first that is asked for, or else the first.
func (o *outcome) pairs(taker int, how does, of []*addition) {
	type option struct {
		element
		of    *addition
		sort  string
		alone bool
	}
	var options []option
	for _, a := range of {
		if !a.some.and(o.left).any() {
			continue
		}
		o.look(a)
		i, _ := slices.BinarySearchFunc(a.altered, taker, func(one altered, i int) int { return cmp.Compare(one.receipt, i) })
		is := &a.altered[i]
		gained := is.both.without(o.held[taker]).and(a.some).and(o.left)
		if how == gives {
			gained = gained.and(is.named)
		} else {
			gained = gained.without(is.named)
		}
		if !gained.any() {
			continue
		}
		if gained = gained.and(o.others(taker, a, is.alone)); !gained.any() {
			continue
		}
		o.f.work.take(1 + len(a.elements) + len(a.parts))
		sort := a.sort()
		for _, e := range a.elements {
			if e.some, e.asked = e.some.and(gained), e.asked.and(gained); e.some.any() {
				options = append(options, option{e, a, sort, is.alone})
			}
		}
	}
	slices.SortStableFunc(options, func(a, b option) int { return compareRefs(a.by, b.by) })
	type pair struct {
		other int
		by    *addition
		asked bool
	}
	best := map[int]pair{}
	var hit rootSet
	// Of the changes that do the same at the name one is as good as the next.
	had, hadAsked := map[string]rootSet{}, map[string]rootSet{}
	for _, one := range options {
		some := one.some.without(hadAsked[one.sort]).without(had[one.sort].without(one.asked))
		if !some.any() {
			continue
		}
		hit = hit.or(some)
		had[one.sort], hadAsked[one.sort] = had[one.sort].or(some), hadAsked[one.sort].or(some.and(one.asked))
		some.each(func(root int) bool {
			is := pair{o.firstOther(taker, one.of, one.alone, root), one.of, one.asked.has(root)}
			if first, there := best[root]; !there || is.other < first.other || is.other == first.other && is.asked && !first.asked {
				best[root] = is
			}
			return !o.f.work.out
		})
	}
	if o.f.work.out {
		return
	}
	o.left = o.left.without(hit)
	hit.each(func(root int) bool {
		b := o.beside(taker, best[root].other, how, best[root].by)
		b.asked = best[root].asked
		o.found[root].beside = b
		return true
	})
}

// others returns for whom another source gives the name with a change that makes the taker
// give it, where the two do not both do so under the change alone.
func (o *outcome) others(taker int, a *addition, alone bool) rootSet {
	var out rootSet
	s, w := &o.site, o.f.work
	w.take(len(a.altered))
	places := make([]int, 0, len(a.altered))
	for _, one := range a.altered {
		places = append(places, one.receipt-s.from)
		if one.receipt != taker && !(alone && one.alone) {
			out = out.or(one.both)
		}
	}
	out = out.or(s.made.but(places, 0, s.to-s.from, w))
	if !alone {
		out = out.or(s.stayed.but(places, 0, s.to-s.from, w))
	}
	return out
}

// firstOther returns the first of those sources for one proposal.
func (o *outcome) firstOther(taker int, a *addition, alone bool, root int) int {
	first := o.untouched(&o.site.made, root, a.altered)
	if !alone {
		first = min(first, o.untouched(&o.site.stayed, root, a.altered))
	}
	for _, one := range a.altered {
		if !o.f.work.take(1) || one.receipt >= first {
			break
		}
		if one.receipt != taker && one.both.has(root) && !(alone && one.alone) {
			return one.receipt
		}
	}
	return first
}

// untouched returns the first receipt that holds for a proposal and that a change has no part
// in.
func (o *outcome) untouched(t *tree, root int, changed []altered) int {
	for from := 0; ; from++ {
		if from = t.first(root, from, o.f.work); from < 0 {
			return noOne
		}
		if _, isChanged := slices.BinarySearchFunc(changed, o.site.from+from, func(a altered, i int) int { return cmp.Compare(a.receipt, i) }); !isChanged {
			return o.site.from + from
		}
	}
}

// beside is what is noted of a pair.
func (o *outcome) beside(taker, other int, how does, a *addition) *beside {
	from, second := &o.d.all[taker], &o.d.all[other]
	b := &beside{conflict: conflict{cell: o.site.cell, standing: isContested, taker: from.source, owners: []source{second.source}}}
	if second.now && second.stays {
		b.standing = hasFixedOwner
	}
	b.does.source = from.source
	if how == bringsIt {
		b.does.brings, b.does.entry = true, o.site.entry
		first := slices.IndexFunc(a.parts, func(p part) bool { return p.receipt == taker && p.does == bringsIt })
		b.does.source = broughtAs(from.source, o.d.supplies[o.site.rows[a.parts[first].row]].thing)
	} else {
		b.does.composes = slices.ContainsFunc(a.parts, func(p part) bool {
			return p.receipt == taker && p.does == gives && o.composes(p.by, broughtAs(from.source, o.d.supplies[o.site.rows[p.row]].thing).id)
		})
	}
	return b
}

// composes says whether a change is one of a composition that a resource has the names of its engine
// from: what stands for several of them, or an offer for what the resource itself states.
func (o *outcome) composes(change int, id string) bool {
	by := o.d.changes[change].ref
	return by.finding < 0 || slices.ContainsFunc(o.judging.own[id], func(p provision) bool { return p.by == by })
}
