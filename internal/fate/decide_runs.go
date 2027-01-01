package fate

// An entry can get one name from two things as the file is, or from a thing and from a target,
// which gives its region. A target that runs such an entry
// goes on under its old runtime until the author has settled the name, so that the finding
// of the runtime tells of it as long as it is there. That rests on the file alone: whatever
// else is found or offered, and in whichever order it is followed, changes nothing of it.

// running is what is known of the entries that a target runs.
type running struct {
	twice []overlap // what they get twice
	waits bool      // the answer to a question can give one of them a name twice
}

// stay withholds the runtime of each target that runs an entry with a name from two sources.
// Where only the answer to a question can give the entry one, the target waits for the
// answer.
func (m *meeting) stay(w *proposals, held map[ref]reason) {
	if len(w.moved) == 0 {
		return
	}
	all := w.runningOn(m.f.code().ids) // what the targets that list no entries run
	if len(all.twice) == 0 && !all.waits {
		return // so no target runs such an entry
	}
	for _, target := range sortedKeys(w.moved) {
		refs := w.moved[target]
		if !m.f.work.take(1 + len(refs)) {
			return
		}
		on := all
		if _, lists := m.f.target(target)["entries"]; lists {
			on = w.runningOn(m.f.runs(target))
		}
		for _, r := range refs {
			switch {
			case len(on.twice) > 0:
				held[r] = reason{kind: runsTwice, twice: on.twice}
			case on.waits:
				held[r] = reason{kind: runAwaits}
			}
		}
	}
}

func (w *proposals) runningOn(entries []string) *running {
	on := &running{}
	if !w.f.work.take(len(entries)) {
		return on
	}
	for _, entry := range entries {
		if !w.f.canGetTwice(entry) && !w.askers[entry] {
			continue
		}
		if h := w.f.holdings(entry); len(h.twice) > 0 {
			on.twice = append(on.twice, h.overlapIn(entry))
		}
		on.waits = on.waits || w.askers[entry] && w.f.openFor(entry).one
	}
	return on
}

// place withholds the offers that list an entry on a target where the entry has a name from
// two sources: the two meet in the file as it is, and so would on the target. What speaks
// against a name that such an offer gives goes before that, but for the type of a resource.
func (m *meeting) place(w *proposals, held map[ref]reason) {
	for _, entry := range sortedKeys(w.placed) {
		h := w.f.holdings(entry)
		if len(h.twice) == 0 {
			continue
		}
		if !w.f.work.take(len(w.placed[entry])) {
			return
		}
		for _, r := range w.placed[entry] {
			if before, there := held[r]; there && before.kind == nameHeld && before.names.standing >= isContested {
				continue
			}
			held[r] = reason{kind: placesTwice, twice: append(held[r].twice, h.overlapIn(entry))}
		}
	}
}
