package fate

import "slices"

// What a target runs, and what can come to an entry beside what it gets now, are worked out
// here, each once for its key.

// runs returns the entries that a target runs, sorted. All targets that list none share one
// answer.
func (f *file) runs(target string) []string {
	entries, states := f.target(target)["entries"]
	if !states {
		return f.code().ids
	}
	placed := mapOf(entries)
	if !f.work.take(1 + len(placed)) {
		return nil
	}
	var out []string
	for entry, placement := range placed {
		if placement == "container" {
			out = append(out, entry)
		}
	}
	slices.Sort(out)
	return out
}

func newAnswers() *answers { return &answers{has: map[string]bool{}} }

func (a *answers) bring(id string) {
	if id != "" && !a.has[id] {
		a.has[id], a.ids = true, append(a.ids, id)
	}
}

// settled works out what the things give, once all of them are there.
func (f *file) settled(a *answers) *answers {
	if a.holdings == nil {
		a.holdings = f.gathered(a.ids)
		for _, id := range a.ids {
			if f.meetsItself(f.thingOf(id)) {
				a.itself++
			}
		}
	}
	return a
}

// pool returns what the queues of a file give: the author may name any of them where a
// finding asks which one a trigger is for.
func (f *file) pool() *answers {
	facts := f.names()
	if facts.pool == nil {
		a := newAnswers()
		resources := f.section("resources")
		f.work.take(len(resources))
		for _, id := range sortedKeys(resources) {
			if f.typeOf(id) == "queue" {
				a.bring(id)
			}
		}
		facts.pool = f.settled(a)
	}
	return facts.pool
}

// cargo returns what the wagons with the path of an entry use, which a target brings to it,
// or nil.
func (f *file) cargo(entry string) *answers {
	facts, code := f.names(), f.code()
	if facts.cargo == nil {
		facts.cargo = map[string]*answers{}
		wagons := f.section("seams")
		f.work.take(len(wagons))
		for _, id := range sortedKeys(wagons) {
			wagon := mapOf(wagons[id])
			tied, ok := f.tiedTo(wagon)
			items := listOf(wagon["uses"])
			if !ok || !f.work.take(1+len(items)) {
				continue
			}
			if facts.cargo[tied] == nil {
				facts.cargo[tied] = newAnswers()
			}
			for _, item := range items {
				facts.cargo[tied].bring(usedID(item))
			}
		}
	}
	p, stated := code.path[entry]
	if !stated || facts.cargo[p] == nil {
		return nil
	}
	return f.settled(facts.cargo[p])
}
