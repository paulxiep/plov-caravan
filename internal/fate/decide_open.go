package fate

import "slices"

// Until a question is answered, what is offered for the names of the entries that can get
// what an answer brings waits, where the two can meet. Those of any other entry have nothing
// to do with it. An answer can bring the region of a target as well, where the queue would be
// managed beside a local bucket. The same holds beside a thing whose names cannot be read,
// since no one can say what else has them.

// scope is what the answers to a question can mean for the names of an entry.
type scope struct {
	// one says that one of the things can give the entry a name that it has from another
	// source, or one name twice. two says that two of them can that the entry asks for.
	one, two bool
}

// openFor says what the queue that is asked for can mean for an entry, once for all its
// triggers.
func (f *file) openFor(entry string) scope {
	if f.openKnown == nil {
		f.openKnown = map[string]scope{}
	}
	known, there := f.openKnown[entry]
	if !there {
		queues := f.pool()
		one, both := f.meetsAnswers(entry, queues)
		known = scope{one, f.uses().asks[entry] > 1 && len(queues.twice) > both}
		f.openKnown[entry] = known
	}
	return known
}

// meetsAnswers says whether one of some things can give an entry a name twice, and how many
// of the names that several of them give the entry has. A thing that the entry gets already
// brings nothing. What the entry has of the things is counted, so that an entry costs what it
// gets, however many things there are.
func (f *file) meetsAnswers(entry string, a *answers) (one bool, twice int) {
	itself := 0
	for _, ids := range [][]string{f.uses().of[entry], f.uses().bound[entry]} {
		if !f.work.take(len(ids)) {
			return false, 0
		}
		for _, id := range ids {
			if a.has[id] && f.meetsItself(f.thingOf(id)) {
				itself++
			}
		}
	}
	one = a.itself > itself
	now := f.holdings(entry).by
	for _, setting := range sortedKeys(now) {
		if !f.work.take(1 + len(now[setting])) {
			return false, 0
		}
		theirs, has := a.by[setting], 0
		for _, from := range now[setting] {
			if _, there := slices.BinarySearchFunc(theirs, from, compareSources); there {
				has++
			}
		}
		one = one || len(theirs) > has
		if len(theirs) > 1 {
			twice++
		}
	}
	return one, twice
}

// await notes that offers wait for the answer to a question. Of several questions the last one
// counts, and what an entry gets goes after what the answers bring themselves.
func (w *judging) await(refs []ref, by question) {
	w.f.work.take(len(refs))
	for _, r := range refs {
		w.on(r).awaits = by
	}
}

// waitFor holds the offers for the names of an entry that an answer to a question can give
// it a second time: the names of what it gets, what comes to it, and where it is listed.
func (w *judging) waitFor(entry string) {
	open := w.openTo(entry)
	if len(open) == 0 {
		return
	}
	for _, q := range open {
		if len(w.placed[entry]) == 0 {
			break
		}
		var one bool
		if q == w.queue {
			one = w.f.openFor(entry).one
		} else {
			one, _ = w.f.meetsAnswers(entry, q.brings)
		}
		if one {
			w.await(w.placed[entry], q.question)
		}
	}
	w.waitForRegion(entry, open)
	for _, ids := range w.at(entry) {
		for _, id := range ids {
			t := w.f.thingOf(id)
			given, links := w.f.givenBy(t), w.links[entry][id]
			if !w.f.work.take(1 + len(open)*(1+len(given)+len(w.names[t]))) {
				return
			}
			for _, q := range open {
				if len(links) > 0 && slices.ContainsFunc(given, func(n name) bool {
					_, there := another(q.brings.by[n.setting], n.source)
					return there
				}) {
					w.await(links, q.question)
				}
				for _, n := range w.names[t] {
					if w.meets(q.all, t, n.name) {
						w.await(n.needs, q.question)
					}
				}
			}
		}
	}
}

// waitAlone does the same for the names of what the answers bring themselves, by whatever
// else can be where they bring it.
func (w *judging) waitAlone() {
	for _, q := range w.inTurn() {
		for _, id := range q.brings.ids {
			t := w.f.thingOf(id)
			if !w.f.work.take(1 + (1+len(q.others))*len(w.names[t])) {
				return
			}
			for _, n := range w.names[t] {
				if !q.single && w.meets(q.all, t, n.name) || w.meets(q.there, t, n.name) ||
					slices.ContainsFunc(q.others, func(other *answering) bool { return w.meets(other.all, t, n.name) }) {
					w.await(n.needs, q.question)
				}
			}
		}
	}
}

// besideUnread holds the offers that have to do with the names of an entry which gets
// something whose names cannot be read: those that give what it gets, or can get, a name,
// that bring something to it, or that list it. The same holds where the answer to a question
// of its own can be such a thing, which can still be given.
//
// What a wagon would bring can wait itself, once its names can be read. But it goes before a
// new name for something else, so that such a name waits for it.
//
// An offer that corrects a thing is judged as any other is.
func (w *judging) besideUnread(entry string) {
	if len(w.unread) == 0 {
		return
	}
	all := w.at(entry)
	received, comes := all[:2], all[2]
	if !w.f.work.take(1 + len(received[0]) + len(received[1]) + len(comes)) {
		return
	}
	var why unreadCause
	for _, ids := range received {
		for _, id := range ids {
			w.firstUnread(&why, id)
		}
	}
	if why.by != readable {
		w.hold(w.asks[entry], why)
	} else if w.askers[entry] {
		why = w.queue.unread
	}
	for _, id := range comes {
		t := w.f.thingOf(id)
		if by := w.unread[t]; why.by == readable && by != readable {
			w.hold(w.links[entry][id], unreadCause{t, by})
		} else if why.by != readable && len(w.f.givenBy(t))+len(w.names[t]) > 0 {
			w.hold(w.links[entry][id], why)
		}
	}
	if why.by != readable {
		w.hold(w.placed[entry], why)
	} else {
		for _, id := range comes {
			w.firstUnread(&why, id)
		}
		for _, q := range w.openTo(entry) {
			if why.by == readable {
				why = q.unread
			}
		}
	}
	if why.by == readable {
		return
	}
	for _, ids := range all {
		for _, id := range ids {
			w.holdNames(w.f.thingOf(id), why)
		}
	}
}

// waitUnread holds the names of what the wagons of a question bring where something comes to
// the same entry whose names cannot be read, as besideUnread does once that is answered.
func (w *judging) waitUnread() {
	for _, q := range w.inTurn() {
		if q == w.queue {
			continue // see besideUnread
		}
		why := q.unread
		if why.by == readable {
			why = q.beside
		}
		for _, other := range q.others {
			if why.by == readable {
				why = other.unread
			}
		}
		if why.by == readable {
			continue
		}
		for _, id := range q.brings.ids {
			w.holdNames(w.f.thingOf(id), why)
		}
	}
}

// holdNames holds the offers that give a thing a name.
func (w *judging) holdNames(t thing, why unreadCause) {
	if !w.f.work.take(1 + len(w.names[t])) {
		return
	}
	for _, n := range w.names[t] {
		w.hold(n.needs[len(n.needs)-1:], why)
	}
	w.hold(w.chooses[t], why)
}

func (w *judging) hold(refs []ref, why unreadCause) {
	w.f.work.take(len(refs))
	for _, r := range refs {
		if !w.corrects[r] {
			w.on(r).unread = why
		}
	}
}
