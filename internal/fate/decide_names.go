package fate

import (
	"cmp"
	"encoding/binary"
	"maps"
	"slices"
)

// Who has which setting name is judged on the file as it is. An offer that would give an entry
// a name is shown only where nothing else gives the entry that name now, and nothing else that
// the findings ask for would give it. What has the name now stays in place for that, also
// where another offer would take it away: no offer counts on another one.
//
// Each entry is judged by itself, by what it uses, by the queues of its triggers and by the
// region that a target gives it, and whichever targets list it. That region is a source as any
// other is: where some target gives it, the entry has the name now, and where the findings ask for
// what would bring it, the entry would get it. No edit takes it away, so it is never counted on to
// go.

// judging holds the proposals of a call against the file and against each other.
type judging struct {
	*proposals
	// found has what speaks against each offer.
	found map[ref]*nameVerdict
	// itself says which things give one name twice, or would.
	itself map[thing]bool
	// receipts are what the results of groups are worked out from, and space is kept for that.
	receipts receipts
	space    *space
	// toKeep is what the receipts are made of, and ready is what that took, or 0 before it is done.
	parted parted
	toKeep []kept
	ready  int
	// limit is that of the rounds, and efforts are what the groups of each batch took.
	limit   int
	efforts []effort
	// sorting are the steps for the order of the batches, which are in none of these.
	sorting int
	// optional are the steps that went into the groups, their preparation among them.
	optional int
}

// space is what each batch of groups is worked out in.
type space struct {
	*grouping
	*holding
}

func (w *judging) on(r ref) *nameVerdict {
	if w.found[r] == nil {
		w.found[r] = &nameVerdict{}
	}
	return w.found[r]
}

// judge works out how each proposal for a name stands. What nothing speaks against is not in
// found.
func (w *proposals) judge() *judging {
	j := &judging{proposals: w, found: map[ref]*nameVerdict{}, itself: map[thing]bool{}, receipts: receipts{number: map[ref]int{}}, limit: roundLimit}
	if !w.changeNames() || w.f.work.out {
		return j
	}
	entries := j.touched()
	w.prepareOpen()
	j.waitAlone()
	for _, entry := range entries {
		j.waitFor(entry)
	}
	j.waitUnread()
	for _, entry := range entries {
		j.besideUnread(entry)
		j.meetNames(entry)
		if w.f.work.out {
			return j
		}
	}
	for r, v := range j.found {
		if !v.settle() {
			delete(j.found, r)
		}
	}
	j.share()
	return j
}

// needsGroup says whether others have to change with a proposal, whatever else is changed.
func (v *nameVerdict) needsGroup() bool {
	return v.standing == needsTogether && v.decisive.premise() != byRoute
}

// prepareGroups makes what the groups of the proposals that need others are worked out from. It is
// made once for a call, and each time that groups are asked for it is paid for alike, so that no
// answer depends on what was asked before it.
func (w *judging) prepareGroups() {
	work := w.f.work
	if w.ready > 0 {
		work.spend(w.ready)
		return
	}
	before := work.left
	var roots []ref
	work.take(1 + len(w.found))
	for r, v := range w.found {
		if v.needsGroup() {
			roots = append(roots, r)
		}
	}
	slices.SortFunc(roots, compareRefs)
	for _, k := range w.toKeep {
		if work.out {
			break
		}
		w.keep(k.entry, k.all, k.now, k.asked)
	}
	w.receipts.numbers(roots)
	w.settleReceipts()
	if work.out {
		w.receipts = receipts{number: map[ref]int{}} // it is left as it was in the middle of something
		return
	}
	w.ready = before - work.left
}

func compareRefs(a, b ref) int {
	return cmp.Or(cmp.Compare(a.finding, b.finding), cmp.Compare(a.offer, b.offer))
}

// settle takes the strongest standing, and says whether anything speaks against the proposal.
// A conflict that needs a second change counts only where there is no other.
func (v *nameVerdict) settle() bool {
	if v.awaits != noQuestion {
		v.standing = awaitsAnswer
	}
	if v.unread.by != readable {
		v.standing = isUnread
	}
	// A conflict that needs another change counts only where there is none without.
	at := byRoute
	for _, c := range v.conflicts {
		at = min(at, c.premise())
	}
	counts := func(c conflict) bool { return c.premise() == at }
	for _, c := range v.conflicts {
		if counts(c) {
			v.standing = max(v.standing, c.standing)
		}
	}
	slices.SortStableFunc(v.conflicts, compareConflicts)
	if first := slices.IndexFunc(v.conflicts, func(c conflict) bool { return c.standing == v.standing && counts(c) }); first >= 0 {
		v.decisive = v.conflicts[first]
	}
	return v.standing != isSafe
}

// touched returns the entries for which something would change, sorted.
func (w *judging) touched() []string {
	touched := map[string]bool{}
	reached := func(t thing) {
		for _, entries := range [][]string{w.f.uses().users[t.id], w.bound[t.id], w.linked[t.id]} {
			w.f.work.take(len(entries))
			for _, entry := range entries {
				touched[entry] = true
			}
		}
	}
	for t := range w.names {
		reached(t)
	}
	for t := range w.worded {
		reached(t)
	}
	for t := range w.chooses {
		reached(t)
	}
	for id := range w.region.by {
		reached(thing{"resources", id})
	}
	for entry := range w.links {
		touched[entry] = true
	}
	for _, refs := range []map[string][]ref{w.placed, w.asks} {
		for entry := range refs {
			touched[entry] = true
		}
	}
	return sortedKeys(touched)
}

// meetsItself says whether a thing gives one name by two details, or would.
func (w *judging) meetsItself(t thing) bool {
	if t.section != "resources" {
		return false
	}
	meets, known := w.itself[t]
	if !known {
		given := w.f.givenBy(t)
		w.f.work.take(len(given) + len(w.names[t]) + len(w.worded[t]))
		all := slices.Clone(given)
		for _, names := range [][]wanted{w.names[t], w.worded[t]} {
			for _, n := range names {
				all = append(all, n.name)
			}
		}
		meets = severalGive(all)
		w.itself[t] = meets
	}
	return meets
}

// taking is a name that an entry would get from something that does not give it the name now,
// with the offers that are withheld where that cannot be.
type taking struct {
	name
	refs []ref
	// thing gives it, and needs are the changes without which that does not have the name.
	thing thing
	needs []ref
	// links are the changes that bring the thing to the entry, where it does not get it now.
	links []ref
	from  origination
}

// origination is what brings a name to an entry.
type origination uint8

const (
	// brought: something that has the name comes to the entry.
	brought origination = iota
	// offeredTo: something that the entry gets is offered the name.
	offeredTo
	// worded: words ask for the name.
	worded
	// later: an offer does that comes after another one.
	later
	// gotAlready: something comes to the entry that it gets already by a trigger. An offer to name it
	// in "uses" as well gives each name from the same source, and is judged like any other for
	// that, and brings nothing new.
	gotAlready
)

// summary is what the sources that a name of an entry has now mean for whoever would get it
// as well. It is worked out once from all of them, and says as much of each one.
type summary struct {
	stays, goes []source // sorted: those that keep the name, and those that an offer takes it from
}

func (w *judging) summed(now *holdings, setting string) *summary {
	s, from := &summary{}, now.by[setting]
	if !w.f.work.take(len(from)) {
		return s
	}
	for _, one := range from {
		// A region stays as long as anything gives it.
		all := now.suppliers(setting, one)
		w.f.work.take(len(all))
		if !slices.ContainsFunc(all, func(of source) bool { return len(w.leavers(of, setting)) == 0 }) {
			s.goes = append(s.goes, one)
		} else {
			s.stays = append(s.stays, one)
		}
	}
	return s
}

// meetNames holds what an entry would get to what it gets now, and to what else it would get.
// The sources of each name are looked at once, however many there are.
func (w *judging) meetNames(entry string) {
	uses, links := w.f.uses(), w.links[entry]
	switch len(uses.of[entry]) + len(uses.bound[entry]) + len(links) {
	case 0:
		return
	case 1:
		alone := slices.Concat(uses.of[entry], uses.bound[entry], sortedKeys(links))[0]
		if !w.meetsItself(w.f.thingOf(alone)) && !w.f.zones().passing.any() {
			return // it meets nothing: the region of a target comes to it only with credentials
		}
	}
	now := w.f.holdings(entry)
	if !w.f.work.take(1 + len(uses.of[entry]) + len(uses.bound[entry]) + len(links)) {
		return
	}
	var all []taking
	would := [4]gathering{{}, {}, {}, {}} // by what brings the name
	ofType := gathering{}
	asked := gathering{} // by all that counts now and brings something new
	region := w.regionComes(entry)
	look := func(id string, links []ref) {
		t := w.f.thingOf(id)
		given := w.f.givenBy(t)
		if !w.f.work.take(1 + len(given) + len(w.names[t]) + len(w.worded[t]) + len(w.goes[t])) {
			return
		}
		if kind := w.f.typeOf(id); deliveries[kind] != nil {
			ofType.add(kind, source{t.section, id, ""})
		}
		take := func(from origination, n name, refs, needs []ref) {
			if n.setting == "" || links == nil && slices.Contains(given, n) {
				return
			}
			would[from].add(n.setting, n.source)
			if from != later {
				asked.add(n.setting, n.source)
			}
			all = append(all, taking{name: n, refs: refs, from: from, thing: t, needs: needs, links: links})
		}
		if links != nil {
			for _, n := range given {
				take(brought, n, links, nil)
			}
		}
		if region {
			if links != nil && w.bringsRegion(entry, id) {
				take(brought, ofTarget, links, nil)
			}
			for _, n := range w.region.by[id] {
				take(offeredTo, n.name, n.needs[len(n.needs)-1:], n.needs)
			}
		}
		for _, n := range w.names[t] {
			from := offeredTo
			if n.by().offer == byThen {
				from = later
			}
			take(from, n.name, n.needs[len(n.needs)-1:], n.needs)
		}
		for _, n := range w.worded[t] {
			take(worded, n.name, n.needs, n.needs)
		}
	}
	for _, ids := range [][]string{uses.of[entry], uses.bound[entry]} {
		for _, id := range ids {
			look(id, nil)
		}
	}
	for _, id := range sortedKeys(links) {
		if !uses.boundPairs[use{entry, id}] {
			look(id, links[id])
			continue
		}
		for _, n := range w.f.givenBy(w.f.thingOf(id)) {
			if w.f.work.take(1); n.setting != "" {
				all = append(all, taking{name: n, refs: links[id], from: gotAlready, thing: w.f.thingOf(id)})
			}
		}
	}
	for _, sources := range append(would[:], ofType, asked) {
		sources.settle()
	}

	w.toKeep = append(w.toKeep, kept{entry, all, now, asked})
	cells := map[string]*summary{}
	for _, t := range all {
		if !w.f.work.take(1) {
			return
		}
		if t.from == later {
			continue // it is judged once its finding is there
		}
		found := make([]conflict, 0, 2)
		against := func(as standing, owners []source) {
			found = append(found, conflict{cell: cell{entry, t.setting}, standing: as, taker: t.source, owners: owners})
		}
		rivals := rivalsOf(t, would)
		if _, taken := another(now.by[t.setting], t.source); taken {
			if cells[t.setting] == nil {
				cells[t.setting] = w.summed(now, t.setting)
			}
			if _, fixed := another(cells[t.setting].stays, t.source); fixed {
				against(hasFixedOwner, cells[t.setting].stays)
			} else {
				against(needsTogether, cells[t.setting].goes) // others that ask for it as well: see decide_result.go
			}
		} else if rivals != nil {
			against(isContested, rivals)
		} else if alike := w.alike(t, ofType); alike != nil {
			// Whichever of the old names it is.
			found = append(found, conflict{cell: cell{entry, ""}, standing: sharesType, taker: t.source.whole(), owners: alike})
		} else if _, there := another(would[later][t.setting], t.source); there && t.from == offeredTo {
			against(isContested, would[later][t.setting])
		}
		if !w.f.work.take(len(found) * len(t.refs)) {
			return
		}
		if len(found) == 0 {
			continue
		}
		by := w.via(entry, t)
		for _, r := range t.refs {
			one := w.on(r)
			for _, c := range found {
				c.via = by
				one.conflicts = append(one.conflicts, c)
			}
		}
	}
}

// via returns the first change that would bring to an entry what is asked to get a name there, or
// nil where it comes already or by the very change that asks for the name.
func (w *judging) via(entry string, t taking) *act {
	if t.from == brought || len(t.links) == 0 || !w.f.work.take(len(t.links)) || slices.Contains(t.links, t.refs[0]) {
		return nil
	}
	return &act{brings: true, source: broughtAs(t.source, t.thing), entry: entry}
}

// broughtAs is the source as it is brought to an entry. The setting that says which engine a
// type has comes with a thing, and so does the region of a target.
func broughtAs(s source, t thing) source {
	if s.section == "selector" || s == targetRegion {
		return source{t.section, t.id, ""}
	}
	return s
}

// rivalsOf returns the sources that would get the name of a taking from another proposal, or
// nil. To use a thing goes before a new name for another one, in every order.
func rivalsOf(t taking, would [4]gathering) []source {
	var against []origination
	switch t.from {
	case brought:
		against = []origination{brought}
	case offeredTo:
		against = []origination{brought, offeredTo, worded}
	case worded:
		against = []origination{brought, offeredTo}
	}
	for _, from := range against {
		if _, there := another(would[from][t.setting], t.source); there {
			return would[from][t.setting]
		}
	}
	return nil
}

// alike returns the resources of a type of which an entry would get the old name of one, if
// it gets another one. The old format gave the entry one of the two under that name, so the
// name is for the author to give, whatever the other one is called now. What brings the
// resource to the entry stays: to use both is nothing to refuse.
func (w *judging) alike(t taking, ofType gathering) []source {
	kind := w.f.typeOf(t.source.id)
	if t.source.section != "resources" || t.from != offeredTo || !isOldName(kind, t.name) {
		return nil
	}
	if _, there := another(ofType[kind], t.source.whole()); there {
		return ofType[kind]
	}
	return nil
}

// mostExamined is how many conflicts are looked at for one offer, beside those of the first thing
// that it changes. A thing without any counts as one.
const mostExamined = 1000

// parted is what speaks against offers that change several things at once, by the thing.
type parted struct {
	own     map[ref]*nameVerdict // of the offers themselves
	ways    map[ref][]heldPart   // of the ways that they are among
	targets map[ref]string       // of which an offer changes the default
	// ids are the resources that have something against a default, in the order of compareParts.
	ids   []string
	found map[string]heldPart
}

// heldPart is what speaks against one of the things. It is late where another offer has to be made as
// well before the offer changes that thing.
type heldPart struct {
	*nameVerdict
	late bool
}

// premise is that of what decides in a part.
func (p heldPart) premise() premise {
	c := p.decisive
	c.late = p.late
	return c.premise()
}

// compareParts puts what speaks the most against an offer first. As in settle, what the offer brings
// about by itself goes before all that needs another change, and what has no conflict comes last.
func compareParts(a, b heldPart) int {
	none := func(p heldPart) int { return min(1, len(p.conflicts)) }
	return cmp.Or(cmp.Compare(none(b), none(a)), cmp.Compare(a.premise(), b.premise()), cmp.Compare(b.standing, a.standing))
}

// knownJoins are the verdicts that are made of several, by the numbers of these.
type knownJoins struct {
	number map[heldPart]int
	made   map[string]*nameVerdict
}

// whole returns all that speaks against an offer, as far as it is looked at. In found is the verdict
// of the one thing that decides, which has the same standing. Offers against which the same speaks
// share what is made here, by known.
func (w *judging) whole(r ref, known *knownJoins) *nameVerdict {
	p := &w.parted
	target, isDefault := p.targets[r]
	if p.ways[r] == nil && !isDefault {
		return w.found[r]
	}
	var all []heldPart
	if v := p.own[r]; v != nil {
		all = append(all, heldPart{v, false})
	}
	all = append(all, p.ways[r]...)
	if !w.f.work.take(1 + len(all)) {
		return w.found[r]
	}
	if isDefault {
		// One more than are looked at shows that there are more.
		stated, most := w.f.target(target), len(all)+mostExamined+2
		for _, id := range p.ids {
			if len(all) == most || !w.f.work.take(1) {
				break
			}
			if overriding(stated, id) == "" {
				all = append(all, p.found[id])
			}
		}
	}
	if len(all) == 0 || len(all) == 1 && !all[0].late {
		return w.found[r]
	}
	if v := w.merged(all, known); v != nil {
		w.found[r] = v
	}
	return w.found[r]
}

// merged makes one verdict of several, or none where the work runs out.
func (w *judging) merged(all []heldPart, known *knownJoins) *nameVerdict {
	slices.SortStableFunc(all, compareParts)
	// That something is not looked at is noted, whatever its rank is: a hint says it, and nothing of what it is.
	var key []byte
	n, room, partly := 0, mostExamined, false
	for ; n < len(all); n++ {
		one := all[n]
		if n > 0 {
			size := max(1, len(one.conflicts))
			if size > room {
				partly = true
			}
			if room == 0 {
				break
			}
			room -= min(room, size)
		}
		if _, there := known.number[one]; !there {
			known.number[one] = len(known.number) + 1 // none is 0
		}
		key = binary.AppendUvarint(key, uint64(known.number[one]))
	}
	if partly {
		key = append(key, 0)
	}
	if v := known.made[string(key)]; v != nil {
		return v
	}
	v := &nameVerdict{partly: partly}
	room = mostExamined
	for i, one := range all[:n] {
		of := one.conflicts
		if i > 0 {
			of = of[:min(room, len(of))]
			room -= max(1, len(of))
		}
		if !w.f.work.take(1 + len(of)) {
			return nil
		}
		for _, c := range of {
			c.late = one.late
			v.conflicts = append(v.conflicts, c)
		}
		if v.unread.by == readable {
			v.unread = one.unread
		}
		v.awaits = max(v.awaits, one.awaits)
	}
	v.settle()
	// One thing can come in two ways.
	v.conflicts = slices.CompactFunc(v.conflicts, func(a, b conflict) bool {
		return a.cell == b.cell && a.taker == b.taker && a.standing == b.standing && a.isVia(b.via) // the one with the least condition is first
	})
	known.made[string(key)] = v
	return v
}

// share gives what is found for a way to its offers. For the defaults that is once for each
// target on which one of those resources states no composition.
func (w *judging) share() {
	if !w.f.work.take(1 + len(w.found)) {
		return
	}
	p := &w.parted
	*p = parted{own: maps.Clone(w.found), ways: map[ref][]heldPart{}, targets: map[ref]string{}, found: map[string]heldPart{}}
	found := p.found
	best := map[ref]heldPart{}
	give := func(r ref, one heldPart) {
		has, there := best[r]
		if v := p.own[r]; !there && v != nil {
			has, there = heldPart{v, false}, true
		}
		if !there || compareParts(one, has) < 0 {
			has = one
		}
		best[r], w.found[r] = has, has.nameVerdict
	}
	for i, one := range w.ways {
		v := w.found[ref{-i - 1, 0}]
		if v == nil {
			continue
		}
		delete(w.found, ref{-i - 1, 0})
		if one.offers == nil {
			found[one.of] = heldPart{v, one.late}
		}
		if !w.f.work.take(1 + len(one.offers)) {
			return
		}
		for _, o := range one.offers {
			of, late := p.ways[o.offer], one.late || o.after != none
			give(o.offer, heldPart{v, late})
			if last := len(of) - 1; last >= 0 && of[last].nameVerdict == v {
				of[last].late = of[last].late && late
				continue
			}
			p.ways[o.offer] = append(of, heldPart{v, late})
		}
	}
	ids := sortedKeys(found)
	// A target has the first one that is for it, so what speaks against its default the most is first.
	w.f.work.take(len(ids))
	slices.SortStableFunc(ids, func(a, b string) int { return compareParts(found[a], found[b]) })
	p.ids = ids
	for _, target := range sortedKeys(w.defaults) {
		for _, r := range w.defaults[target] {
			p.targets[r] = target
		}
		for _, id := range ids {
			if !w.f.work.take(1) {
				return
			}
			if overriding(w.f.target(target), id) == "" { // at most as many are passed over as it states
				for _, r := range w.defaults[target] {
					give(r, found[id])
				}
				break
			}
		}
	}
}
