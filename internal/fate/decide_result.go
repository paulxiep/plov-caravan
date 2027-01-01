package fate

import (
	"cmp"
	"slices"
)

// What comes of a group of proposals when all of it is made, and nothing else, is read off here
// at the names that its changes have a part in: two sources that both give an entry one name
// then, of which not both do now.

// outcome is what is found for a batch of proposals.
type outcome struct {
	*grouping
	*holding
	found []chain // by proposal
	all   rootSet // those whose groups are known
	// blocked and contested have the first name of each kind, for the proposals that have one.
	hasBlocked, hasContested rootSet
	blocked, contested       [maxRoots]conflict
	unread                   [maxRoots]unreadCause
	lookout
}

// explained is the last of what a call works out, and nothing that it returns but the words for these
// proposals rests on it: what comes of those that need others, with what is left of the budget. What
// that takes is spent, but the call goes on where it is not enough. Then nothing is known of any of
// them, whatever was found of some.
func (w *judging) explained(roots []ref, asked func(ref) bool) map[ref]*nameVerdict {
	of := w.f.work
	left := *of
	w.f.work = &left
	out := w.outcomes(roots, asked)
	w.f.work = of
	if left.out {
		left.left = 0 // the rest is spent as well, so that it does not matter what of the work ran out
	}
	w.optional = of.left - left.left
	of.left = left.left
	if left.out {
		for _, r := range roots {
			v := *w.found[r]
			v.chain = &chain{end: endsOpen, open: openBudget}
			out[r] = &v
		}
	}
	return out
}

// outcomes works out what comes of some proposals that need others, all of them together, and
// returns their verdicts with that. What is found for one does not depend on the others. asked
// says whether what the call returns asks for a change.
func (w *judging) outcomes(roots []ref, asked func(ref) bool) map[ref]*nameVerdict {
	out := map[ref]*nameVerdict{}
	roots = slices.Compact(slices.SortedFunc(slices.Values(roots), compareRefs))
	if len(roots) == 0 {
		return out
	}
	if w.prepareGroups(); w.f.work.out {
		return out
	}
	if w.space == nil {
		g := w.grouping()
		w.space = &space{g, g.holding()}
	}
	if len(roots) > maxRoots {
		before := w.f.work.left
		roots = w.space.inTurn(roots)
		w.sorting += (before - w.f.work.left) / w.f.work.unit
	}
	for batch := range slices.Chunk(roots, maxRoots) {
		before := w.f.work.left
		w.space.forget()
		o := &outcome{grouping: w.space.grouping, holding: w.space.holding, found: make([]chain, len(batch)), lookout: lookout{asked: asked, ofFinding: map[int]rootSet{}}}
		o.begin(w.receipts.numbers(batch))
		o.find()
		o.hold()
		o.weigh()
		o.leaveOut(batch)
		if w.f.work.out {
			w.space = nil // it is left as it was in the middle of something
			return out
		}
		for i, r := range batch {
			v := *w.found[r]
			v.chain = &o.found[i]
			out[r] = &v
		}
		o.effort.rounds = slices.Max(o.rounds[:])
		o.effort.steps = (before - w.f.work.left) / w.f.work.unit
		w.efforts = append(w.efforts, o.effort)
	}
	return out
}

// weigh reads the results of the groups off.
func (o *outcome) weigh() {
	all := firstRoots(len(o.roots)).without(o.open)
	o.all, o.left = all, all
	o.f.work.take(len(o.roots) + len(o.near))
	for i, c := range o.roots {
		finding := o.d.changes[c].ref.finding
		o.ofFinding[finding] = o.ofFinding[finding].or(only(i))
	}
	for _, m := range o.near {
		if o.f.work.out {
			return
		}
		o.meet(m)
		o.lookBeside(m)
	}
	unknown, ring := o.unknown(), o.inRing(o.live)
	for root := range o.found {
		c := &o.found[root]
		c.rounds = o.rounds[root]
		switch {
		case o.open.has(root):
			*c = chain{end: endsOpen, open: o.why[root], rounds: o.rounds[root]}
		case o.hasBlocked.has(root):
			c.end, c.at = endsBlocked, o.blocked[root]
		case o.hasContested.has(root):
			c.end, c.at = endsContested, o.contested[root]
		case unknown.has(root):
			c.end, c.unread = endsUnknown, o.unread[root]
		case ring.has(root):
			c.end = endsInRing
		}
	}
}

// meet looks for two sources that give a name once a group is made. Where one of them gives it
// now, the group leaves that in place.
func (o *outcome) meet(m int) {
	at := &o.d.meetings[m]
	held := o.held[at.from:at.to]
	var once, twice, stays rootSet
	for i, those := range held {
		if o.d.all[at.from+i].now {
			stays = stays.or(those)
		} else {
			once, twice = once.or(those), twice.or(once.and(those))
		}
	}
	blocked := once.and(stays).and(o.all).without(o.hasBlocked)
	contested := twice.and(o.all).without(o.hasContested)
	if !blocked.or(contested).any() {
		return
	}
	o.hasBlocked, o.hasContested = o.hasBlocked.or(blocked), o.hasContested.or(contested)
	o.f.work.take(len(held))
	var one, two, owned, kept rootSet // for whom that is found
	for i, those := range held {
		d := &o.d.all[at.from+i]
		if !d.now {
			those.without(one).each(func(root int) bool {
				if blocked.has(root) {
					o.blocked[root] = conflict{cell: at.cell, standing: hasFixedOwner, taker: d.source, owners: o.blocked[root].owners}
				}
				if contested.has(root) {
					o.contested[root] = conflict{cell: at.cell, standing: isContested, taker: d.source}
				}
				return true
			})
			those.and(one).without(two).and(contested).each(func(root int) bool {
				o.contested[root].owners = []source{d.source}
				return true
			})
			one, two = one.or(those), two.or(one.and(those))
			continue
		}
		// What keeps the name goes before what only stays for another reason.
		those = those.and(blocked).without(kept)
		if !d.stays {
			those = those.without(owned)
		} else {
			kept = kept.or(those)
		}
		owned = owned.or(those)
		those.each(func(root int) bool { o.blocked[root].owners = []source{d.source}; return true })
	}
}

// unknown finds for each proposal the first thing of its group whose names cannot be read.
func (o *outcome) unknown() rootSet {
	var out rootSet
	var those []int
	o.f.work.take(len(o.members))
	for _, c := range o.members {
		if v := o.judging.found[o.d.changes[c].ref]; v != nil && v.unread.by != readable {
			those = append(those, c)
		}
	}
	cause := func(c int) unreadCause { return o.judging.found[o.d.changes[c].ref].unread }
	slices.SortFunc(those, func(a, b int) int {
		return cmp.Or(compareThings(cause(a).thing, cause(b).thing), compareRefs(o.d.changes[a].ref, o.d.changes[b].ref))
	})
	for _, c := range those {
		o.inGroup[c].without(out).each(func(root int) bool { o.unread[root] = cause(c); return true })
		out = out.or(o.inGroup[c])
	}
	return out
}

// leaveOut notes the names of the conflicts of each proposal where nothing that it has a part in
// holds any more once its group is made. Several proposals can share one verdict, and its
// conflicts are looked at once.
func (o *outcome) leaveOut(batch []ref) {
	sharing := map[*nameVerdict]rootSet{}
	var verdicts []*nameVerdict
	for root, r := range batch {
		if o.open.has(root) {
			continue
		}
		v := o.judging.found[r]
		if !sharing[v].any() {
			verdicts = append(verdicts, v)
		}
		sharing[v] = sharing[v].or(only(root))
	}
	for _, v := range verdicts {
		o.effort.deps += len(v.conflicts)
		if !o.f.work.take(len(v.conflicts)) {
			return
		}
		// Mostly one list is that of all that share the verdict.
		lists := []mootFor{{some: sharing[v]}}
		for i := 0; i < len(v.conflicts); {
			at, own, gives := v.conflicts[i].cell, false, rootSet{}
			for ; i < len(v.conflicts) && v.conflicts[i].cell == at; i++ {
				c := &v.conflicts[i]
				if c.standing == needsTogether && c.via == nil {
					own, gives = true, gives.or(o.keptBy(c))
				}
			}
			if own {
				lists = o.addMoot(lists, at, sharing[v].without(gives))
			}
		}
		for _, one := range lists {
			one.some.each(func(root int) bool { o.found[root].moot = one.cells; return true })
		}
	}
}

// mootFor are the names that are left out for some proposals.
type mootFor struct {
	some  rootSet
	cells []cell
}

func (o *outcome) addMoot(lists []mootFor, at cell, some rootSet) []mootFor {
	for i := range len(lists) {
		one := &lists[i]
		both, rest := one.some.and(some), one.some.without(some)
		if o.f.work.take(1); !both.any() {
			continue
		}
		if rest.any() {
			o.f.work.take(len(one.cells))
			lists = append(lists, mootFor{rest, slices.Clone(one.cells)})
			one = &lists[i]
		}
		one.some, one.cells = both, append(one.cells, at)
	}
	return lists
}

// keptBy says for which proposals something holds at the name of a conflict that they have a
// part in, or that is its taker and gives the entry the name already, as by a trigger. A name
// without a meeting point is left to all: nothing that is offered brings anything new to it.
func (o *outcome) keptBy(c *conflict) rootSet {
	i, there := slices.BinarySearchFunc(o.d.meetings, c.cell, func(m meetingPoint, at cell) int { return compareCells(m.cell, at) })
	if !there {
		return everyRoot
	}
	m := &o.d.meetings[i]
	k, there := slices.BinarySearchFunc(o.d.all[m.from:m.to], c.taker, func(one receipt, s source) int { return compareSources(one.source, s) })
	if o.f.work.take(1); !there || !o.d.all[m.from+k].now {
		return o.gives[i]
	}
	if o.isNear[i] {
		return o.gives[i].or(o.held[m.from+k])
	}
	var out rootSet
	for _, s := range o.d.all[m.from+k].supplies {
		out = out.or(o.holds(s))
	}
	return out
}

// withAsked notes which of the second changes that a proposal needs are asked for.
func (w *judging) withAsked(v *nameVerdict, asked func(ref) bool) *nameVerdict {
	if v.decisive.via == nil {
		return v // then none is told
	}
	out := *v
	out.viaAsked = map[act]bool{}
	for _, c := range v.conflicts {
		links := w.links[c.via.entry][c.via.source.id]
		if !w.f.work.take(1 + len(links)) {
			break
		}
		out.viaAsked[*c.via] = slices.ContainsFunc(links, asked)
	}
	return &out
}
