package fate

import (
	"cmp"
	"math"
	"slices"

	"github.com/paulxiep/caravan/internal/load"
)

// pairs are the pairs of a target and an entry that a row is about. A file can hold
// 20,000 targets and 9,000 entries, so the pairs are not all looked at: they are visited
// in the order in which their findings are given, and a call stops when it has enough.
type pairs struct {
	// target says whether the row looks at a target, given as the holder of the row's key.
	target condition
	// entries returns the entries that can be in a pair, whatever the target. skips says
	// whether one is not in a pair with this target.
	entries func(*file) []string
	skips   func(p place, entry string) bool
}

// all is the number of hits that no file reaches.
const all = math.MaxInt

// runPairs finds the pairs of a row, the first most of them in the public order, and says
// whether it stopped at that. All findings of a row have one code, so the order is that of
// the positions of the targets and then of the messages.
func (f *file) runPairs(r *row, most int, raise func(hit)) (stopped bool) {
	type at struct {
		load.Position
		place
	}
	var targets []at
	level, key := split(r.at)
	f.holders(level, func(holder string, in any, names []string) {
		value, stated := mapOf(in)[key]
		p := place{holder: holder, in: in, names: names, key: key, value: value, stated: stated}
		if mapOf(in) != nil && f.work.take(1) && r.pairs.target.met(f, p) {
			targets = append(targets, at{f.position(hit{row: r, place: p}), p})
		}
	})
	if len(targets) == 0 {
		return false
	}
	order := func(a, b at) int { return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column)) }
	slices.SortStableFunc(targets, order)

	entries := r.pairs.entries(f)
	if !f.work.take(len(entries)) {
		return false
	}
	message := map[string]string{}
	for _, id := range entries {
		message[id] = f.the("entries", id)
	}
	slices.SortStableFunc(entries, func(a, b string) int { return cmp.Compare(message[a], message[b]) })

	count := 0
	for len(targets) > 0 {
		// Targets that are written as aliases of one text stand at one position.
		n := 1
		for n < len(targets) && order(targets[0], targets[n]) == 0 {
			n++
		}
		for _, id := range entries {
			for _, t := range targets[:n] {
				if !f.work.take(1) {
					return false
				}
				if r.pairs.skips != nil && r.pairs.skips(t.place, id) {
					continue
				}
				if count == most {
					return true
				}
				count++
				raise(hit{row: r, place: t.place, entry: id})
			}
		}
		targets = targets[n:]
	}
	return false
}
