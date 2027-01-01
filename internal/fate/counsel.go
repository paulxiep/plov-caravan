package fate

// counsel is what one finding says to do in the end.
type counsel struct {
	verdict
	f      *file
	hit    hit
	offers []offer // those that are left, without their words
}

func (c counsel) hint() string { return c.f.say(c.hit, c.verdict, shown) }

// meet returns the counsel of each hit of one call, where all of them are told.
func (f *file) meet(hits []hit) []counsel {
	all := make([]int, len(hits))
	for i := range all {
		all[i] = i
	}
	return f.met(hits).counsels(all)
}

// met decides what the hits of one call come to.
func (f *file) met(hits []hit) *meeting {
	changes := make([]change, len(hits))
	for i, h := range hits {
		if !f.work.take(1) {
			break
		}
		changes[i] = f.changeOf(h)
	}
	return f.decide(hits, changes)
}

// counsels returns the counsel of some hits, by their numbers, where these are told and no
// others.
func (m *meeting) counsels(returned []int) []counsel {
	out := make([]counsel, len(returned))
	for k, v := range m.concluded(returned) {
		i := returned[k]
		out[k] = counsel{verdict: v, f: m.f, hit: m.hits[i]}
		for _, number := range v.left {
			o := m.changes[i].offers[number]
			if to, there := v.amended[number]; there {
				o.edits, o.renames = to.edits, false
			}
			out[k].offers = append(out[k].offers, offer{revision: o})
		}
	}
	return out
}
