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
	skips   func(f *file, p place, entry string) bool
	// listed returns the map of a target that has the entries which can be in a pair with it, where
	// it states one. Then no other entry is looked at.
	listed func(p place) (entries map[string]any, states bool)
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
	look := func(p place) {
		if f.work.take(1) && r.pairs.target.met(f, p) {
			targets = append(targets, at{f.position(hit{row: r, place: p}), p})
		}
	}
	f.holders(level, func(holder string, in any, names []string) {
		if key == "*" {
			f.members(in, func(key string, member any) {
				look(place{holder: holder, in: in, names: append(slices.Clip(names), key), key: key, value: member, stated: true})
			})
			return
		}
		value, stated := mapOf(in)[key]
		if mapOf(in) != nil {
			look(place{holder: holder, in: in, names: names, key: key, value: value, stated: stated})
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

	number := map[string]int{}
	if r.pairs.listed != nil {
		for i, id := range entries {
			number[id] = i
		}
	}

	count := 0
	for len(targets) > 0 {
		// Targets that are written as aliases of one text stand at one position.
		n := 1
		for n < len(targets) && order(targets[0], targets[n]) == 0 {
			n++
		}
		among := entries
		if r.pairs.listed != nil {
			var alike []place
			for _, t := range targets[:n] {
				alike = append(alike, t.place)
			}
			among = f.listedBy(r.pairs, alike, entries, number)
		}
		for _, id := range among {
			for _, t := range targets[:n] {
				if !f.work.take(1) {
					return false
				}
				if r.pairs.skips != nil && r.pairs.skips(f, t.place, id) {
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

// listedBy returns the entries that some targets list, in the order that they are visited in, or
// all where one of the targets states no list. number has the place of each in that order.
func (f *file) listedBy(of *pairs, targets []place, entries []string, number map[string]int) []string {
	var at []int
	for _, p := range targets {
		listed, states := of.listed(p)
		if !states {
			return entries
		}
		if !f.work.take(len(listed)) {
			return nil
		}
		for id := range listed {
			if i, is := number[id]; is {
				at = append(at, i)
			}
		}
	}
	slices.Sort(at)
	var out []string
	for _, i := range slices.Compact(at) {
		out = append(out, entries[i])
	}
	return out
}
