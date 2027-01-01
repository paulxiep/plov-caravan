package fate

import "math/bits"

// maxRoots is for how many proposals at once the results are worked out. One look at a set of
// them is one step.
const maxRoots = 2 * 64

// rootSet is a set of those proposals, by their numbers in the batch.
type rootSet [2]uint64

func (s rootSet) count() int { return bits.OnesCount64(s[0]) + bits.OnesCount64(s[1]) }

func only(root int) rootSet {
	var s rootSet
	s[root/64] = 1 << (root % 64)
	return s
}

// firstRoots is the set of so many.
func firstRoots(n int) rootSet {
	var s rootSet
	for i := range n {
		s = s.or(only(i))
	}
	return s
}

var everyRoot = rootSet{^uint64(0), ^uint64(0)}

func (s rootSet) or(o rootSet) rootSet      { return rootSet{s[0] | o[0], s[1] | o[1]} }
func (s rootSet) and(o rootSet) rootSet     { return rootSet{s[0] & o[0], s[1] & o[1]} }
func (s rootSet) without(o rootSet) rootSet { return rootSet{s[0] &^ o[0], s[1] &^ o[1]} }
func (s rootSet) any() bool                 { return s != rootSet{} }
func (s rootSet) has(root int) bool         { return s[root/64]>>(root%64)&1 != 0 }

// each visits the proposals of a set in order.
func (s rootSet) each(visit func(root int) bool) {
	for i, part := range s {
		for ; part != 0; part &= part - 1 {
			if !visit(64*i + bits.TrailingZeros64(part)) {
				return
			}
		}
	}
}

// tree has a set for each of some places in a row, and finds the first place that has one
// proposal without a look at each. Beside the places it has for each pair what the two have
// together, and so on up to the root.
type tree struct {
	sets []rootSet
	size int // a power of two, from which on the places are
}

// over fills the tree.
func (t *tree) over(places []rootSet) {
	for t.size = 1; t.size < len(places); t.size *= 2 {
	}
	t.sets = append(t.sets[:0], make([]rootSet, 2*t.size)...)
	copy(t.sets[t.size:], places)
	for i := t.size - 1; i > 0; i-- {
		t.sets[i] = t.sets[2*i].or(t.sets[2*i+1])
	}
}

// among returns what the places from one up to another have together, and counts the looks.
func (t *tree) among(from, to int, w *work) rootSet {
	var out rootSet
	for a, b := from+t.size, to+t.size; a < b && w.take(1); a, b = a/2, b/2 {
		if a%2 == 1 {
			out = out.or(t.sets[a])
			a++
		}
		if b%2 == 1 {
			b--
			out = out.or(t.sets[b])
		}
	}
	return out
}

// first returns the first place from one on that has a proposal, or -1.
func (t *tree) first(root, from int, w *work) int {
	i := from + t.size
	if i >= 2*t.size {
		return -1
	}
	for !t.sets[i].has(root) {
		if !w.take(1) {
			return -1
		}
		for i%2 == 1 { // the last one of what is above it
			if i /= 2; i <= 1 {
				return -1
			}
		}
		i++
	}
	for i < t.size && w.take(1) {
		if i *= 2; !t.sets[i].has(root) {
			i++
		}
	}
	return i - t.size
}

// but returns what the places from one up to another have together without some of them, which
// are in order.
func (t *tree) but(some []int, from, to int, w *work) rootSet {
	var out rootSet
	for _, place := range some {
		out = out.or(t.among(from, place, w))
		from = place + 1
	}
	return out.or(t.among(from, to, w))
}
