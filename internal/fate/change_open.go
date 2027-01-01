package fate

import (
	"path"
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// Where a finding asks which queue a trigger is for, or which entry implements a wagon, the
// answer brings something to an entry. What is asked, and what an answer can bring, is
// gathered here once for all that ask the same.

// answering is a question with what an answer can bring.
type answering struct {
	question question
	brings   *answers
	// mix is how the targets can provide those, for the region that they can bring.
	mix *mix
	// single says that an answer brings one of them to an entry, and not all.
	single bool
	// all has the names that those have or are asked to get. there has the names of what the
	// entries that can get it have already, or can get by another answer.
	all, there byName
	// others are the other questions whose answers can go to the same entry. What they bring
	// is in there, or is looked up in them.
	others []*answering
	// unread is the first thing whose names cannot be read of those that an answer can bring,
	// and beside the first of those that the same entries get, or can get by an offer or by
	// another answer.
	unread, beside unreadCause
}

// questions are those of one call.
type questions struct {
	// anywhere is asked by wagons that any entry can implement, and atPath by those of a
	// path that several entries have.
	anywhere *answering
	atPath   map[string]*answering
	// queue is asked by the triggers of the entries of askers.
	queue  *answering
	askers map[string]bool
	again  bool // an entry asks for two of them
}

// wagonAt returns the question of which entry implements a wagon with a path that several
// entries have, or one that any entry can implement.
func (q *questions) wagonAt(path string) *answering {
	if path == "" {
		if q.anywhere == nil {
			q.anywhere = &answering{question: whichEntry, brings: newAnswers()}
		}
		return q.anywhere
	}
	if q.atPath[path] == nil {
		q.atPath[path] = &answering{question: whichEntry, brings: newAnswers()}
	}
	return q.atPath[path]
}

// inTurn returns all questions in a fixed order: the one that any entry can answer, the one
// about queues, and those of the paths.
func (q *questions) inTurn() []*answering {
	var out []*answering
	for _, one := range []*answering{q.anywhere, q.queue} {
		if one != nil {
			out = append(out, one)
		}
	}
	for _, at := range sortedKeys(q.atPath) {
		out = append(out, q.atPath[at])
	}
	return out
}

// openTo returns the questions of which an answer can bring something to an entry.
func (w *proposals) openTo(entry string) []*answering {
	var out []*answering
	if at, stated := w.f.code().path[entry]; stated && w.atPath[at] != nil {
		out = append(out, w.atPath[at])
	}
	if w.anywhere != nil {
		out = append(out, w.anywhere)
	}
	if w.askers[entry] && w.queue != nil {
		out = append(out, w.queue)
	}
	return out
}

// asksOfWagon is the question that the "uses" of a wagon leaves open: which entry implements
// the wagon, where nothing says it, or where the wagon says it in two ways.
func (f *file) asksOfWagon(h hit) *asked {
	wagon := h.object()
	_, old := wagon["path"]
	_, stated := wagon["provider"]
	a := &asked{uses: listOf(h.value)}
	provider, known := f.providerOf(wagon)
	if known {
		a.provider = provider
	}
	if known && !(old && stated) {
		return a
	}
	if len(f.entriesAt(wagon["path"]).entries) > 0 {
		a.question, a.path = whichEntry, path.Clean(textOf(wagon["path"]))
	} else if isEmpty(wagon["provider"]) {
		a.question = whichEntry
	}
	return a
}

// prepareOpen works out what each question can bring and what that meets. Each thing is
// looked at once for each question and each entry that has it.
func (w *proposals) prepareOpen() {
	if len(w.askers) > 0 {
		// The author may name any queue.
		w.queue = &answering{question: whichQueue, brings: w.f.pool(), single: !w.again}
	}
	for _, q := range w.inTurn() {
		w.f.settled(q.brings)
		q.all, q.there = byName{}, byName{}
		q.mix = w.f.mixing(w.mostOf, q.brings.ids)
		for _, id := range q.brings.ids {
			w.sort(q.all, id)
			w.firstUnread(&q.unread, id)
		}
	}
	met := func(q *answering, entries []string) {
		wants := w.wantRegion(q.brings.ids)
		for _, entry := range entries {
			if wants && (w.f.holdings(entry).hasTargetRegion() || w.regionComes(entry, w.openTo(entry)...)) {
				q.there.add("name "+naming.RegionSetting, targetRegion)
			}
			for _, ids := range w.at(entry) {
				for _, id := range ids {
					w.sort(q.there, id)
					w.firstUnread(&q.beside, id)
				}
			}
		}
	}
	bringsToo := func(q, other *answering) {
		for _, id := range other.brings.ids {
			w.sort(q.there, id)
			w.firstUnread(&q.beside, id)
		}
	}
	for _, at := range sortedKeys(w.atPath) {
		q, entries := w.atPath[at], w.f.code().at[at].entries
		met(q, entries)
		if w.anywhere != nil {
			q.others = append(q.others, w.anywhere)
			bringsToo(w.anywhere, q)
		}
		if w.f.work.take(len(entries)) && slices.ContainsFunc(entries, func(entry string) bool { return w.askers[entry] }) {
			q.others = append(q.others, w.queue)
			bringsToo(w.queue, q)
		}
	}
	if w.queue != nil {
		met(w.queue, sortedKeys(w.askers))
		if w.anywhere != nil {
			w.queue.others = append(w.queue.others, w.anywhere)
			bringsToo(w.anywhere, w.queue)
		}
	}
	if w.anywhere != nil {
		met(w.anywhere, w.f.code().ids)
	}
}

// at returns the ids of what an entry gets, by "uses" and by its triggers, and of what an
// offer brings to it.
func (w *proposals) at(entry string) [3][]string {
	return [3][]string{w.f.uses().of[entry], w.f.uses().bound[entry], sortedKeys(w.links[entry])}
}

// firstUnread notes a thing whose names cannot be read, if nothing is noted yet.
func (w *proposals) firstUnread(cause *unreadCause, id string) {
	if t := w.f.thingOf(id); cause.by == readable {
		if by := w.unread[t]; by != readable {
			*cause = unreadCause{t, by}
		}
	}
}

// byName has two sources at most that give each name, and two resources of each type: one
// of them is another one than any that is asked about.
type byName map[string][]source

func (by byName) add(key string, from source) {
	if len(by[key]) < 2 && !slices.ContainsFunc(by[key], from.is) {
		by[key] = append(by[key], from)
	}
}

// sort puts the names of a thing in, those that it has and those that it would get.
func (w *proposals) sort(by byName, id string) {
	t := w.f.thingOf(id)
	if kind := w.f.typeOf(id); deliveries[kind] != nil {
		by.add("type "+kind, source{t.section, t.id, ""})
	}
	given := w.f.givenBy(t)
	if !w.f.work.take(1 + len(given) + len(w.names[t]) + len(w.worded[t])) {
		return
	}
	for _, n := range given {
		if n.setting != "" {
			by.add("name "+n.setting, n.source)
		}
	}
	for _, names := range [][]wanted{w.names[t], w.worded[t]} {
		for _, n := range names {
			if n.setting != "" {
				by.add("name "+n.setting, n.source)
			}
		}
	}
}

// meets says whether another source has a name that an offer gives a thing, or, where that
// is an old name of its type, whether another resource has the type.
func (w *proposals) meets(by byName, t thing, n name) bool {
	kind := w.f.typeOf(t.id)
	if _, there := another(by["name "+n.setting], n.source); there {
		return true
	}
	if t.section != "resources" || !isOldName(kind, n) {
		return false
	}
	_, there := another(by["type "+kind], n.source.whole())
	return there
}

func isOldName(kind string, n name) bool {
	is := func(d delivery) bool { return d.detail == n.source.detail && d.name == n.setting }
	return slices.ContainsFunc(deliveries[kind], is) || slices.ContainsFunc(localDeliveries[kind], is)
}
