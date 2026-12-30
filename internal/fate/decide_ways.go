package fate

import (
	"maps"
	"slices"
)

// A thing can get a name by a change that several offers make, each of them alone, or two of
// them together. Such a change is a way, and has a node of its own. What a way is made of is
// worked out here.

// partOfWay is a way that a change is one of, and also what it takes beside that one.
type partOfWay struct{ way, also int }

// itself stands where a way takes one change alone.
const itself = -1

// pool stands for the defaults of some targets, of which each makes the same. A resource can
// have a name by the default of each target that states nothing of it. The pools are a tree over
// all targets with such an offer, and a way is made by the few pools that leave out the targets
// which do state something. So no offer is noted for each resource.
type pool struct {
	into []int // the pool that has this one in it
	ways []int
}

// settleWay notes which changes a way is made of, but for the defaults of targets.
func (w *judging) settleWay(way int, one way) {
	d := &w.receipts
	if one.offers == nil {
		d.ofDefaults = append(d.ofDefaults, way)
		return
	}
	if !w.f.work.take(len(one.offers)) {
		return
	}
	adds := func(offer, also int) {
		d.changes[offer].ways = append(d.changes[offer].ways, partOfWay{way, also})
	}
	for _, o := range one.offers {
		offer := d.change(o.offer)
		if o.after == none {
			adds(offer, itself)
			continue
		}
		after := d.change(o.after)
		adds(offer, after)
		adds(after, offer)
	}
}

// settleMakers notes which changes make a way, by their findings.
func (w *judging) settleMakers() {
	d := &w.receipts
	w.f.work.take(len(d.changes))
	for c := range d.changes {
		if d.changes[c].maker() {
			d.making = append(d.making, c)
		}
	}
	slices.SortFunc(d.making, func(a, b int) int { return compareRefs(d.changes[a].ref, d.changes[b].ref) })
}

// settleDefaults notes the same for the defaults of targets.
func (w *judging) settleDefaults() {
	d := &w.receipts
	if len(d.ofDefaults) == 0 {
		return
	}
	of := func(way int) string { return w.ways[-d.changes[way].ref.finding-1].of }
	stated := map[string][]int{} // by resource: the targets that state something of it
	for _, way := range d.ofDefaults {
		stated[of(way)] = nil
	}
	targets := sortedKeys(w.defaults)
	leaves := 1
	for leaves < len(targets) {
		leaves *= 2
	}
	d.pools = make([]pool, 2*leaves) // the first is none, and the two below i are 2i and 2i+1
	for i := 2; i < len(d.pools); i++ {
		d.pools[i].into = []int{i / 2}
	}
	first := map[string]ref{} // by target
	for i, target := range targets {
		overrides := mapOf(w.f.target(target)["composition"])
		if !w.f.work.take(4 + len(w.defaults[target]) + len(overrides)) {
			return
		}
		for _, id := range sortedKeys(overrides) {
			if _, asked := stated[id]; asked && overriding(w.f.target(target), id) != "" {
				stated[id] = append(stated[id], i)
			}
		}
		first[target] = slices.MinFunc(w.defaults[target], compareRefs)
		for _, r := range w.defaults[target] {
			c := d.change(r)
			d.changes[c].pools = append(d.changes[c].pools, leaves+i)
		}
	}
	inOrder := slices.SortedFunc(maps.Keys(first), func(a, b string) int { return compareRefs(first[a], first[b]) })
	for _, way := range d.ofDefaults {
		without := stated[of(way)]
		from := 0
		for _, next := range append(slices.Clone(without), len(targets)) {
			w.pooled(way, leaves+from, leaves+next)
			from = next + 1
		}
		for _, target := range inOrder {
			i, _ := slices.BinarySearch(targets, target)
			if _, passed := slices.BinarySearch(without, i); w.f.work.take(1) && !passed {
				c := &d.changes[d.change(first[target])]
				c.firstOf = append(c.firstOf, way)
				break
			}
		}
	}
}

// pooled adds a way to the pools that together have the leaves of a row.
func (w *judging) pooled(way, from, to int) {
	pools := w.receipts.pools
	adds := func(i int) { pools[i].ways = append(pools[i].ways, way) }
	for ; from < to && w.f.work.take(1); from, to = from/2, to/2 {
		if from%2 == 1 {
			adds(from)
			from++
		}
		if to%2 == 1 {
			to--
			adds(to)
		}
	}
}
