package fate

import (
	"fmt"
	"slices"
)

// Many changes can do the same at a name, as the many offers that are one way each. What one
// of them does there is worked out for all of them at once. Which of them is told is found
// after that.

// element is a change with those that it does something for.
type element struct {
	by   ref
	some rootSet
	// asked are those of them for whom another finding asks for it.
	asked rootSet
}

// asOne are changes that make the same ways, for whom each of them does. A change that does
// something else as well is alone.
type asOne struct {
	elements []element // by their findings
	some     rootSet
	asked    rootSet
	itself   int // the change, if it does something else, or none
	// ways are those that it makes alone, and pairs those that it makes with one of the group.
	ways, pairs []int
}

const noChange = -1

// makers are what can make a way, for the proposals of a batch.
type makers struct {
	all []*asOne
	by  map[int][]int // by the way, and by a change that does something else as well
}

// maker says whether a change makes a way with others or alone.
func (c *changeNode) maker() bool { return len(c.ways)+len(c.firstOf) > 0 }

func (c *changeNode) onlyMakes() bool {
	return len(c.brings)+len(c.names)+len(c.ends)+len(c.takes) == 0
}

// makersOf works out who can make a way, once for a batch.
func (o *outcome) makersOf() *makers {
	if o.makers != nil {
		return o.makers
	}
	o.makers = &makers{by: map[int][]int{}}
	same := map[string]*asOne{}
	for _, c := range o.d.making {
		of := &o.d.changes[c]
		size := 1 + len(of.ways) + len(of.firstOf)
		if o.at[c] == 0 {
			o.effort.nodes++
		}
		if o.effort.deps += size - 1; !o.f.work.take(4 * size) {
			break
		}
		for _, some := range o.makes(c) {
			if len(some.ways)+len(some.pairs) == 0 && of.onlyMakes() {
				continue
			}
			key := fmt.Sprint(some.ways, some.pairs)
			one := same[key]
			if one == nil || !of.onlyMakes() {
				one = &asOne{ways: some.ways, pairs: some.pairs, itself: noChange}
				if of.onlyMakes() {
					same[key] = one
				} else {
					one.itself = c
				}
				o.makers.add(one)
			}
			one.add(o.elementOf(of.ref, some.some))
		}
	}
	return o.makers
}

func (m *makers) add(one *asOne) {
	number := len(m.all)
	m.all = append(m.all, one)
	if one.itself != noChange {
		m.by[one.itself] = append(m.by[one.itself], number)
	}
	for _, ways := range [][]int{one.ways, one.pairs} {
		for _, way := range ways {
			m.by[way] = append(m.by[way], number)
		}
	}
}

// add keeps an element for those that have none before it, or none that is asked for.
func (a *asOne) add(e element) {
	e.asked = e.asked.without(a.asked)
	if e.some = e.some.without(a.some).or(e.asked); e.some.any() {
		a.elements, a.some, a.asked = append(a.elements, e), a.some.or(e.some), a.asked.or(e.asked)
	}
}

func (o *outcome) elementOf(by ref, some rootSet) element {
	e := element{by: by, some: some}
	if o.asked(by) {
		e.asked = some.without(o.ofFinding[by.finding])
	}
	return e
}

// makes returns which ways a change makes, by those for whom it is the same.
func (o *outcome) makes(c int) []struct {
	some        rootSet
	ways, pairs []int
} {
	type making = struct {
		some        rootSet
		ways, pairs []int
	}
	of := &o.d.changes[c]
	alone := slices.Clone(of.firstOf)
	shared := map[int]rootSet{}
	for _, part := range of.ways {
		if part.also == itself {
			alone = append(alone, part.way)
		} else {
			shared[part.way] = shared[part.way].or(o.inGroup[part.also])
		}
	}
	slices.Sort(alone)
	alone = slices.Compact(alone)
	out := []making{{some: everyRoot.without(o.inGroup[c]), ways: alone}}
	for _, way := range sortedNumbers(shared) {
		some := shared[way]
		if _, there := slices.BinarySearch(alone, way); there || !some.any() {
			continue
		}
		for i := range len(out) {
			both := out[i].some.and(some)
			if !both.any() {
				continue
			}
			o.f.work.take(1)
			rest := out[i]
			rest.some = rest.some.without(some)
			out[i].some, out[i].pairs = both, append(slices.Clone(out[i].pairs), way)
			if rest.some.any() {
				out = append(out, rest)
			}
		}
	}
	return out
}

func sortedNumbers[V any](of map[int]V) []int {
	out := make([]int, 0, len(of))
	for i := range of {
		out = append(out, i)
	}
	slices.Sort(out)
	return out
}
