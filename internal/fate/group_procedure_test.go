package fate

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// procedure works out one group after another, part by part, as the words of decide_group.go and
// decide_rest.go have it, with plain sets and one proposal at a time.
type procedure struct{ *receipts }

type changeSet map[int]bool

func (s changeSet) hasAny(changes []int) bool {
	return slices.ContainsFunc(changes, func(c int) bool { return s[c] })
}

// next is what a proposal leads to where a receipt counts only if nothing of a set ends it.
func (p procedure) next(root int, ending changeSet) changeSet {
	out := changeSet{root: true}
	for size := 0; size < len(out); {
		size = len(out)
		for _, one := range p.supplies {
			if of := p.all[one.receipt]; !of.now && p.counts(one, out, ending) {
				for _, c := range p.meetings[of.meeting].movers {
					out[c] = true
				}
			}
		}
	}
	return out
}

func (p procedure) counts(one supply, made, ending changeSet) bool {
	reaches := one.route == always
	if !reaches {
		r := p.routes[one.route]
		reaches = made.hasAny(r.by) || slices.ContainsFunc(r.now, func(takers []int) bool { return !ending.hasAny(takers) })
	}
	return reaches && !ending.hasAny(one.ends) && !slices.ContainsFunc(one.needs, func(c int) bool { return !made[c] })
}

// parts are the changes that depend on each other, by what each calls for or takes the reason
// away for, in an order in which what depends on something is after it.
type groupPart struct {
	members changeSet
	mixed   bool
}

func (p procedure) parts() []groupPart {
	n := len(p.changes)
	leads, against := make([]changeSet, n), make([]changeSet, n)
	for i := range n {
		leads[i], against[i] = changeSet{}, changeSet{}
	}
	for _, one := range p.supplies {
		of := p.all[one.receipt]
		if of.now {
			continue
		}
		calls, ends := slices.Clone(one.needs), slices.Clone(one.ends)
		if one.route != always {
			calls = append(calls, p.routes[one.route].by...)
			for _, takers := range p.routes[one.route].now {
				ends = append(ends, takers...)
			}
		}
		for _, mover := range p.meetings[of.meeting].movers {
			for _, c := range calls {
				leads[c][mover] = true
			}
			for _, c := range ends {
				leads[c][mover], against[c][mover] = true, true
			}
		}
	}
	reach := make([]changeSet, n)
	for c := range n {
		reach[c] = maps.Clone(leads[c])
		for size := -1; size < len(reach[c]); {
			size = len(reach[c])
			for next := range maps.Clone(reach[c]) {
				maps.Copy(reach[c], leads[next])
			}
		}
	}
	var out []groupPart
	in := changeSet{}
	for c := range n {
		if in[c] {
			continue
		}
		part := groupPart{members: changeSet{c: true}}
		for other := range reach[c] {
			if reach[other][c] {
				part.members[other] = true
			}
		}
		for member := range part.members {
			in[member] = true
			part.mixed = part.mixed || slices.ContainsFunc(slices.Collect(maps.Keys(against[member])), func(to int) bool { return part.members[to] })
		}
		out = append(out, part)
	}
	// What leads to more parts is before them.
	size := func(part groupPart) int {
		c := slices.Min(slices.Collect(maps.Keys(part.members)))
		all := maps.Clone(reach[c])
		all[c] = true
		return -len(all)
	}
	slices.SortStableFunc(out, func(a, b groupPart) int { return size(a) - size(b) })
	return out
}

// closed is what a bound has in a part, where all before the part is known: made is that of the
// same bound, and ending what counts of the changes that end something.
func (p procedure) closed(root int, part groupPart, made, ending changeSet) changeSet {
	all := maps.Clone(made)
	maps.DeleteFunc(all, func(c int, _ bool) bool { return part.members[c] })
	if part.members[root] {
		all[root] = true
	}
	for size := 0; size < len(all); {
		size = len(all)
		for _, one := range p.supplies {
			if of := p.all[one.receipt]; !of.now && p.counts(one, all, ending) {
				for _, c := range p.meetings[of.meeting].movers {
					if part.members[c] {
						all[c] = true
					}
				}
			}
		}
	}
	return all
}

// group returns the group of a proposal, or why it is not settled, and the most rounds that a
// part took.
func (p procedure) group(root int, parts []groupPart, limit int) (group changeSet, why whyOpen, rounds int) {
	low, high := changeSet{}, changeSet{}
	for _, part := range parts {
		if !part.mixed {
			before := low
			low = p.closed(root, part, low, high)
			high = p.closed(root, part, high, before)
			continue
		}
		outside := maps.Clone(low)
		high = p.closed(root, part, high, outside)
		reached := false
		for c := range part.members {
			reached = reached || high[c]
		}
		for round := 1; reached; round++ {
			before := low
			low = p.closed(root, part, low, high)
			rounds = max(rounds, round)
			if maps.Equal(low, before) {
				break
			}
			if high = p.closed(root, part, high, low); round == limit {
				return nil, openCutOff, limit
			}
		}
	}
	var question []int
	for c := range high {
		if !low[c] {
			question = append(question, c)
		}
	}
	if len(question) > mostInQuestion {
		return nil, openTooMany, rounds
	}
	var found []changeSet
	for choice := range 1 << len(question) {
		tried := maps.Clone(low)
		for i, c := range question {
			if choice>>i&1 == 1 {
				tried[c] = true
			}
		}
		if maps.Equal(p.next(root, tried), tried) {
			found = append(found, tried)
		}
	}
	switch len(found) {
	case 0:
		return nil, openNoSet, rounds
	case 1:
		return found[0], 0, rounds
	}
	return nil, openSeveral, rounds
}

// hasRing says whether some of a group call for each other in it.
func (p procedure) hasRing(group changeSet) bool {
	leads := map[int]changeSet{}
	for c := range group {
		leads[c] = changeSet{}
	}
	for _, one := range p.supplies {
		of := p.all[one.receipt]
		if of.now || !p.counts(one, group, group) {
			continue
		}
		calls := slices.Clone(one.needs)
		if one.route != always {
			calls = append(calls, p.routes[one.route].by...)
		}
		for _, c := range calls {
			for _, mover := range p.meetings[of.meeting].movers {
				if group[c] && group[mover] {
					leads[c][mover] = true
				}
			}
		}
	}
	// Without what leads nowhere, over and over, only rings and what leads to them are left.
	for size := -1; size != len(leads); {
		size = len(leads)
		for one, to := range leads {
			maps.DeleteFunc(to, func(next int, _ bool) bool { return leads[next] == nil })
			if len(to) == 0 {
				delete(leads, one)
			}
		}
	}
	return len(leads) > 0
}

// gives says whether a receipt holds under a set of changes, and no others.
func (p procedure) gives(receipt int, under changeSet) bool {
	return slices.ContainsFunc(p.all[receipt].supplies, func(i int) bool { return p.counts(p.supplies[i], under, under) })
}

// names says whether a change gives a receipt its name where the group brings the source, or
// it comes anyway.
func (p procedure) names(receipt, change int, group, with changeSet) bool {
	return slices.ContainsFunc(p.all[receipt].supplies, func(i int) bool {
		one := p.supplies[i]
		if !slices.Contains(one.needs, change) || !p.counts(one, with, with) {
			return false
		}
		one.needs, one.ends = nil, nil
		return p.counts(one, group, group)
	})
}

// besideOne returns what is beside a group, as text: each change, each name and each pair is
// looked at.
func (p procedure) besideOne(group changeSet) string {
	var others []int
	for c, one := range p.changes {
		if !group[c] && one.ref.finding >= 0 {
			others = append(others, c)
		}
	}
	for _, m := range p.meetings {
		for taker := m.from; taker < m.to; taker++ {
			if p.gives(taker, group) {
				continue
			}
			first := map[bool]int{} // by whether the change brings the source
			for _, c := range others {
				with, alone := maps.Clone(group), changeSet{c: true}
				with[c] = true
				if !p.gives(taker, with) {
					continue
				}
				for other := m.from; other < m.to; other++ {
					if other == taker || !p.gives(other, with) || p.gives(taker, alone) && p.gives(other, alone) {
						continue
					}
					brings := !p.names(taker, c, group, with)
					if was, there := first[brings]; !there || other < was {
						first[brings] = other
					}
				}
			}
			for _, brings := range []bool{false, true} {
				if other, there := first[brings]; there {
					return fmt.Sprint(m.cell, p.all[taker].source, p.all[other].source, brings)
				}
			}
		}
	}
	return ""
}

// mootOnes returns the names of a proposal's own conflicts at which nothing that it has a part
// in holds under its group, and that the source of the conflict has not either way, as text.
func (p procedure) mootOnes(root int, v *nameVerdict, group changeSet) string {
	partOf := func(one supply) bool {
		return slices.Contains(one.needs, root) || one.route != always && slices.Contains(p.routes[one.route].by, root)
	}
	var out []cell
	for _, c := range v.conflicts {
		if c.standing != needsTogether || c.via != nil {
			continue
		}
		gives := slices.ContainsFunc(p.supplies, func(one supply) bool {
			of := p.all[one.receipt]
			return p.meetings[of.meeting].cell == c.cell && (partOf(one) || of.now && of.source == c.taker) && p.counts(one, group, group)
		})
		meets := slices.ContainsFunc(p.meetings, func(m meetingPoint) bool { return m.cell == c.cell })
		if meets && !gives && !slices.Contains(out, c.cell) {
			out = append(out, c.cell)
		}
	}
	return fmt.Sprint(out)
}

// secretsAndWagons is a file of a few entries, secrets that take names of one another, and
// wagons that bring some of them to an entry.
func secretsAndWagons(random *rand.Rand) string {
	ids := []string{"a", "b", "c", "d", "e", "f"}
	some := func(most int) string {
		var out []string
		for _, i := range random.Perm(len(ids))[:1+random.Intn(most)] {
			out = append(out, ids[i])
		}
		return "[" + strings.Join(out, ", ") + "]"
	}
	name := func() string { return []string{"A", "B", "C", "D"}[random.Intn(4)] }
	text := "name: s\nentries:\n"
	for i := range 4 {
		text += "  e" + decimal(i) + ": {path: p" + decimal(i) + ", uses: " + some(3) + "}\n"
	}
	text += "secrets:\n"
	for _, id := range ids {
		text += "  " + id + ": {from: env, name: " + name() + ", path: " + name() + "}\n"
	}
	text += "seams:\n"
	for i := range 1 + random.Intn(3) {
		text += "  W" + decimal(i) + ": {impl: x, path: p" + decimal(random.Intn(4)) + ", uses: " + some(2) + "}\n"
	}
	return text + dockerRuns("e0", "e1", "e2", "e3")
}

// settledByChoice is a file in which one group does not come out of the steps, and is the only
// one of its choices that a step leaves as it is. It was found by a search.
var settledByChoice = `name: s
entries:
  e0: {path: p0, uses: [s5, s3, s1]}
  e1: {path: p1, uses: [s7, s5]}
  e2: {path: p2, uses: [s5, s7, s1]}
  e3: {path: p3, uses: [s7, s2, s3]}
  e4: {path: p4, uses: [s7, s0, s2]}
  e5: {path: p5, uses: [s7, s0]}
secrets:
  s0: {from: env, name: N5, path: N3}
  s1: {from: env, name: N6, path: N3}
  s2: {from: env, name: N3, path: N5}
  s3: {from: env, name: N5, path: N6}
  s4: {from: env, name: N4, path: N4}
  s5: {from: env, name: N3, path: N0}
  s6: {from: env, name: N2, path: N6}
  s7: {from: env, name: N2, path: N6}
seams:
  W0: {impl: x, path: p3, uses: [s7, s1]}
  W1: {impl: x, path: p0, uses: [s1, s6]}
  W2: {impl: x, path: p3, uses: [s0, s5]}
  W3: {impl: x, path: p5, uses: [s5]}
` + dockerRuns("e0", "e1", "e2", "e3", "e4", "e5")

// TestGroupsAreThoseOfTheProcedure holds the groups of all proposals of a file, worked out
// together, to the groups that the procedure gives one by one.
func TestGroupsAreThoseOfTheProcedure(t *testing.T) {
	random, w := rand.New(rand.NewSource(6)), wrongs{}
	settled, chosen, pairs, moot, rings, knots, closeWithout := 0, 0, 0, 0, 0, 0, 0.0
	closest := map[string]float64{} // to the bound, by what the file has
	open, rounds := map[whyOpen]int{}, map[int]int{}
	// The last one leaves more in question than is tried, should a ring stay that nothing leads to.
	byHand := []string{settledByChoice, layered(8), besideRings(4), stillBrought, broughtAlready, ringThatIsLeft(9), grpRing(5), grpRing(14), grpLinks(4, [][2]int{{0, 1}, {1, 0}, {2, 3}, {3, 2}}, nil)}
	for i := range 3 * filesOfDecisions {
		text := secretsAndWagons(random)
		if i%3 == 0 {
			text = grpAnyLinks(random)
		}
		if i < len(byHand) {
			text = byHand[i]
		}
		f := fileOf(t, text)
		var hits []hit
		for _, one := range f.findings() {
			hits = append(hits, one.hit)
		}
		names := f.met(hits).names
		if names == nil {
			continue
		}
		var roots []ref
		for r, v := range names.found {
			if v.needsGroup() {
				roots = append(roots, r)
			}
		}
		if len(roots) == 0 {
			continue
		}
		slices.SortFunc(roots, compareRefs)
		if len(names.ways) > 0 {
			continue
		}
		if i%5 == 4 { // the limit is seldom reached otherwise
			names.limit = 2
		}
		chains := names.outcomes(roots, func(ref) bool { return false })
		for _, s := range names.efforts {
			of := fmt.Sprintf("rings %t, mixed %t, tries %t, knots %t", s.inRings > 0, s.inMixed > 0, s.tries > 0, s.again > 0)
			if s.again > 0 {
				without := s
				without.again = 0
				closeWithout = max(closeWithout, float64(s.steps)/float64(without.bound()))
				knots++
			}
			if closest[of] = max(closest[of], float64(s.steps)/float64(s.bound())); s.steps > s.bound() {
				w.add(text, "%d steps, and at most %d are to be: %+v", s.steps, s.bound(), s)
			}
		}
		p, g := procedure{&names.receipts}, names.grouping()
		parts := p.parts()
		g.begin(p.numbers(roots))
		g.find()
		for i, c := range g.roots {
			want, why, took := p.group(c, parts, names.limit)
			got := changeSet{}
			for k := range g.d.changes {
				if g.inGroup[k].has(i) {
					got[k] = true
				}
			}
			if is, b := "", chains[roots[i]].chain.beside; want != nil {
				if b != nil {
					is = fmt.Sprint(b.cell, b.taker, b.owner(), b.does.brings)
					pairs++
				}
				if besides := p.besideOne(want); is != besides {
					w.add(text, "%v: beside the group is %q, and is to be %q", roots[i], is, besides)
				}
			}
			if v := chains[roots[i]]; want == nil {
				said := f.sayNames(v, shown)
				first, ends := strings.CutSuffix(said, notSettled)
				if first = strings.TrimSuffix(first, ", and more names come twice in the same way"); !ends || !strings.HasSuffix(first, " now") || strings.Contains(first, "decide") || strings.Contains(first, "together") || strings.Contains(first, "enough") {
					w.add(text, "%v: what is not settled is told as %q", roots[i], said)
				}
			} else {
				if is, moots := fmt.Sprint(v.chain.moot), p.mootOnes(c, v, want); is != moots {
					w.add(text, "%v: moot is %s, and is to be %s", roots[i], is, moots)
				}
				moot += min(len(v.chain.moot), 1)
			}
			switch {
			case why != 0:
				open[why]++
			case !maps.Equal(p.next(c, p.next(c, want)), want):
				w.add(text, "%v: %v does not lead to itself", roots[i], want)
			case g.low[c].has(i) && g.effort.tries > 0:
				chosen++
			default:
				settled++
			}
			if is := chains[roots[i]].chain; want != nil && is.end <= endsInRing {
				if has := p.hasRing(want); has != (is.end == endsInRing) {
					w.add(text, "%v: a ring in the group %v: %t", roots[i], want, has)
				} else if has {
					rings++
				}
			}
			rounds[took]++
			if is := chains[roots[i]].chain; is.open != why || is.rounds != took || (is.end == endsOpen) != (why != 0) {
				w.add(text, "%v: open for %d after %d rounds, and is to be for %d after %d", roots[i], is.open, is.rounds, why, took)
			}
			if g.open.has(i) != (want == nil) || !maps.Equal(got, want) {
				w.add(text, "%v: the group is %v, open %t, and is to be %v", roots[i], got, g.open.has(i), want)
			}
		}
	}
	t.Logf("%d are settled, and %d of files with choices; open by reason %v, by rounds %v; %d have a pair beside them, %d a name that is moot, and %d a ring", settled, chosen, open, rounds, pairs, moot, rings)
	t.Logf("the most steps, as a part of the bound: %v", closest)
	t.Logf("%d batches have a knot, and take at most %.2f of the bound without what is allowed for it", knots, closeWithout)
	if settled < filesOfDecisions/4 || chosen == 0 || len(open) < 4 || pairs < filesOfDecisions/4 || moot == 0 || rings < 100 || knots == 0 {
		t.Error("too few to show anything")
	}
	w.report(t)
}

// grpLinks is a file in which a wagon needs one change for each of some secrets that it brings,
// w# for s#. A link from one number to another one says that the first change leads to a new name
// for the secret of the other one, which then does not need its own. Rings of these links have one
// group, several or none, and take the more rounds the longer the way is that settles them.
func grpLinks(n int, links [][2]int, free []int) string {
	var entries, secrets strings.Builder
	brought, holds := []string{}, []string{}
	for k, l := range links {
		r := strings.NewReplacer("#", decimal(l[0]), "N", decimal(l[1]), "K", decimal(k))
		entries.WriteString(r.Replace("  mK: {uses: [w#, uK]}\n  nK: {uses: [uK, sN]}\n"))
		secrets.WriteString(r.Replace("  uK: {from: env, name: Z#, path: XN}\n"))
	}
	for i := range n {
		r := strings.NewReplacer("#", decimal(i))
		secrets.WriteString(r.Replace("  s#: {from: env, name: X#, path: F#}\n  w#: {from: env, name: X#, path: Z#}\n"))
		brought, holds = append(brought, "s"+decimal(i)), append(holds, "w"+decimal(i))
	}
	for _, i := range free { // needed whatever becomes of the secret
		brought = append(brought, "t"+decimal(i))
		secrets.WriteString("  t" + decimal(i) + ": {from: env, name: X" + decimal(i) + "}\n")
	}
	return "name: s\nseams: {W: {impl: x, path: a, uses: [" + strings.Join(brought, ", ") + "]}}\nentries:\n  api: {path: a, uses: [" + strings.Join(holds, ", ") + "]}\n" +
		entries.String() + "secrets:\n" + secrets.String() + dockerRuns("api")
}

// grpAnyLinks is one of these files at random.
func grpAnyLinks(random *rand.Rand) string {
	n := 2 + random.Intn(4)
	var links [][2]int
	for from := range n {
		for _, to := range random.Perm(n)[:random.Intn(3)] {
			links = append(links, [2]int{from, to})
		}
	}
	var free []int
	if random.Intn(3) == 0 {
		free = append(free, random.Intn(n))
	}
	return grpLinks(n, links, free)
}

// grpRing is a ring of links, which the first one settles, as it is needed whatever else is.
func grpRing(n int) string {
	var links [][2]int
	for i := range n {
		links = append(links, [2]int{i, (i + 1) % n})
	}
	return grpLinks(n, links, []int{0})
}

// TestGroupRoundLimit: a group is settled in as many rounds as the limit allows, and with one
// more it is open, whatever is worked out with it and in whichever order.
func TestGroupRoundLimit(t *testing.T) {
	took := map[int]int{}
	for n := 3; n < 4*roundLimit; n++ {
		text := grpRing(n)
		rounds := groupMeasureOf(t, text, 1000).rounds
		took[rounds] = n
		if m := groupMeasureOf(t, text, rounds); m.rounds != rounds || m.steps > m.bound {
			t.Errorf("%d: %+v", n, m)
		}
		v := namesOf(t, checked(t, text), strings.ReplaceAll(wagonUses, "%", "W"))
		want := whyOpen(0)
		if rounds > roundLimit {
			want = openCutOff
		}
		if v.chain.open != want || (v.chain.end == endsOpen) != (want != 0) || v.chain.rounds != min(rounds, roundLimit) {
			t.Errorf("%d takes %d rounds, and is %+v", n, rounds, v.chain)
		}
	}
	t.Logf("the largest ring by rounds: %v", took)
	for _, rounds := range []int{roundLimit - 1, roundLimit, roundLimit + 1} {
		if took[rounds] == 0 {
			t.Errorf("no ring takes %d rounds", rounds)
		}
	}
}
