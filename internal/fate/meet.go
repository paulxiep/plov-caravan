package fate

import "slices"

// A row makes its offers from its own place. Here all offers of one call are held against
// the file and against each other, before any is shown. An offer that does not hold beside
// the rest is withheld, and its finding says what has to be settled and asks for it. Offers
// that meet nothing stay as they are.
//
// Two things hold for what is shown, whichever offer of each finding an author takes:
//   - The offers of one report can be followed in any order, each as it is written there,
//     and all orders give one file. No entry has a setting name twice in it that it does not
//     have twice already.
//   - No offer rests on another one that is to be followed first. Changes that are right only
//     together are left to the author, with what has to be changed together. Once the file is
//     changed and checked again, what is shown then is judged on that file.
//
// What is withheld is an offer. What a finding knows of the file as it is, and each reason that
// was found before, is still told.
//
// Where the author has a question to answer, the answer decides, and not the order.
//
// The checks work on the edits alone and know no row:
//   - the file itself bears what each writes and takes out (meet_places.go);
//   - what an offer rests on is not changed by another one (meet_order.go);
//   - no two write one place differently, or leave nothing in a map (meet_places.go);
//   - no two come to something else in another order (meet_turns.go);
//   - none names what another one takes away (meet_places.go);
//   - each place takes what is written there (meet_places.go);
//   - no entry gets one setting name from two sources, of which the region of a target is one
//     (decide_names.go), or could by what an answer brings (decide_open.go), and a target that
//     runs one which does already stays as it is until that is settled (decide_runs.go).

// ref is one offer of one finding, both by their numbers. An offer keeps the number that it
// had at the beginning.
type ref struct{ finding, offer int }

type meeting struct {
	f       *file
	hits    []hit
	changes []change
	// left are the offers of each finding that nothing speaks against so far, as they are to
	// be made, and told is what is decided of the finding.
	left [][]revision
	told []verdict
	// why has the reason of each offer that is withheld, and before the one that it waits
	// for, where that is what it waits for.
	why    map[ref]reason
	before map[ref]ref
	// names has how the proposals for names stand, once that is decided.
	names *judging
}

func (f *file) meeting(hits []hit, changes []change) *meeting {
	m := &meeting{f: f, hits: hits, changes: changes, left: make([][]revision, len(hits)), told: make([]verdict, len(hits)), why: map[ref]reason{}, before: map[ref]ref{}}
	for i, c := range changes {
		m.left[i] = slices.Clone(c.offers)
		m.told[i] = f.byItself(c)
	}
	return m
}

// byItself is what is decided of a finding that meets no other one, but for its offers.
func (f *file) byItself(c change) verdict {
	v := verdict{asks: c.asks, ruleOnly: c.further}
	if c.notices != nil {
		v.existing = f.existing(*c.notices)
	}
	if c.asksFor != nil && c.asksFor.question == whichQueue && !c.further {
		v.open = f.openFor(c.asksFor.entry)
	}
	return v
}

// decide decides what the findings of one call come to. The work is counted, and past the budget
// the answer is not whole. What comes of changes that depend on each other is worked out in
// concluded, for the findings that are told.
func (f *file) decide(hits []hit, changes []change) *meeting {
	m := f.meeting(hits, changes)
	for _, check := range []func(*meeting) map[ref]reason{
		(*meeting).unfounded, (*meeting).written, (*meeting).inAnyOrder, (*meeting).emptied, (*meeting).lost,
		(*meeting).unsettled, (*meeting).refused, (*meeting).owned,
	} {
		held := check(m)
		if f.work.out {
			break
		}
		m.withhold(held)
	}
	m.explain()
	for i, offers := range m.left {
		for _, o := range offers {
			m.told[i].left = append(m.told[i].left, o.number)
		}
	}
	return m
}

// concluded returns what is decided of some findings, by their numbers, as a call returns them
// that tells these and no others. It changes nothing of the meeting.
func (m *meeting) concluded(returned []int) []verdict {
	out := make([]verdict, len(returned))
	isReturned := map[int]bool{}
	for k, i := range returned {
		out[k], isReturned[i] = m.told[i], true
	}
	var told []*reason // that are about names
	var roots []ref
	known := &knownJoins{map[heldPart]int{}, map[string]*nameVerdict{}}
	for k := range out {
		if !m.f.work.take(1 + len(out[k].reasons)) {
			return out
		}
		out[k].reasons = slices.Clone(out[k].reasons)
		for n := range out[k].reasons {
			if why := &out[k].reasons[n]; why.kind == nameHeld {
				if v := m.names.whole(why.by, known); v != nil {
					why.names = v
				}
				told = append(told, why)
				if why.names.needsGroup() {
					roots = append(roots, why.by)
				}
			}
		}
	}
	if len(told) == 0 {
		return out
	}
	// asked says whether a finding that is told asks for a change: by an offer that nothing
	// speaks against, or in its words.
	asked := func(r ref) bool {
		if !isReturned[r.finding] || r.offer == ofWords {
			return isReturned[r.finding] && !m.told[r.finding].wordsHeld
		}
		return slices.Contains(m.told[r.finding].left, r.offer)
	}
	for _, why := range told {
		why.names = m.names.withAsked(why.names, func(r ref) bool { return r.finding != why.by.finding && asked(r) })
	}
	if m.f.work.out {
		return out
	}
	groups := m.names.explained(roots, asked)
	for _, why := range told {
		if v := groups[why.by]; v != nil {
			why.names = v
		}
		why.by = ref{} // it is said by the number of a finding, and what is told is not
	}
	return out
}

// owned finds the offers that cannot be made because of who has which setting name.
func (m *meeting) owned() map[ref]reason {
	held := map[ref]reason{}
	w := m.f.proposalsOf(m.changes)
	m.names = w.judge()
	for r, v := range m.names.found {
		held[r] = reason{kind: nameHeld, names: v, by: r}
	}
	m.place(w, held)
	m.stay(w, held)
	return held
}

// offers visits every offer that is left, in order, until the work is used up. A visit is one
// look at each of its edits.
func (m *meeting) offers(visit func(ref, *revision)) {
	for i, offers := range m.left {
		for k := range offers {
			o := &offers[k]
			if !m.f.work.take(1 + len(o.edits)) {
				return
			}
			visit(ref{i, o.number}, o)
		}
	}
}

// sure says whether a finding leaves nothing to decide: it has one offer and asks nothing.
func (m *meeting) sure(finding int) bool {
	return !m.told[finding].asks && len(m.left[finding]) == 1
}

// withhold takes offers away. Of what one check says of the offers of a finding the reason of
// the first one is told, but what is against the words goes before it.
func (m *meeting) withhold(held map[ref]reason) {
	if len(held) == 0 {
		return
	}
	for i := range m.told {
		var why []reason
		m.left[i] = slices.DeleteFunc(m.left[i], func(o revision) bool {
			r := ref{i, o.number}
			one, isHeld := held[r]
			if isHeld {
				one.of, m.why[r] = o.number, one
				why = append(why, one)
			}
			return isHeld
		})
		if one, isHeld := held[ref{i, ofWords}]; isHeld {
			one.of, m.told[i].wordsHeld = ofWords, true
			why = []reason{one}
		}
		if len(why) > 0 {
			m.told[i].asks = true
			m.told[i].reasons = append(m.told[i].reasons, why[0])
		}
	}
}

// explain looks at what the offers wait for that are to be followed after another one. That
// one can be withheld itself, by a check that came later. Then what it waits for in turn is
// what the author is told, so that the words send no one to a finding that shows nothing.
func (m *meeting) explain() {
	ends := map[ref]ref{}
	for i := range m.told {
		for k, why := range m.told[i].reasons {
			if why.kind != needsTurn {
				continue
			}
			then, isHeld := m.why[m.endOfTurns(ref{i, why.of}, ends)]
			if !isHeld || then.kind == needsTurn {
				continue
			}
			if !then.isDependence() {
				then.kind = turnIsHeld
			}
			then.of = why.of
			m.told[i].reasons[k] = then
		}
	}
}

// endOfTurns returns the last offer of those that wait for each other, from one of them on:
// the one that waits for no turn. An offer can be in several parts of the file, and wait in
// each for another one, so there is no bound to how many there are. ends has what is known,
// so that each is passed once.
func (m *meeting) endOfTurns(r ref, ends map[ref]ref) ref {
	var way []ref
	for m.why[r].kind == needsTurn && m.f.work.take(1) {
		end, known := ends[r]
		if known {
			r = end
			break
		}
		way, ends[r] = append(way, r), m.before[r]
		r = m.before[r]
	}
	for _, one := range way {
		ends[one] = r
	}
	return r
}
