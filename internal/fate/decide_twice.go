package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// What a file gives twice already is found here, apart from what its findings offer. It is
// whole, and shares what is known of the entries.

// overlapping asks what some entries get twice from a thing, or, where none is named, from
// all that they get with what the wagons of their paths use.
type overlapping struct {
	of      thing
	entries []string
}

func (f *file) existing(o overlapping) []overlap {
	if o.of != (thing{}) {
		return f.twiceFrom(o.of, o.entries)
	}
	var out []overlap
	for _, entry := range o.entries {
		out = append(out, f.twiceWithCargo(entry)...)
	}
	return out
}

func (h *holdings) overlapIn(entry string) overlap {
	return overlap{entry, [][]string{h.twice}, []*holdings{h}}
}

// twiceFrom returns the names that some entries get from a thing, and from another source or
// from another detail of it.
func (f *file) twiceFrom(t thing, entries []string) []overlap {
	var out []overlap
	given := f.givenBy(t)
	if !f.work.take(len(entries)) {
		return nil
	}
	for _, entry := range entries {
		if !f.canGetTwice(entry) {
			continue
		}
		if !f.work.take(len(given)) {
			break
		}
		var settings []string
		h := f.holdings(entry)
		for _, n := range given {
			if len(h.by[n.setting]) > 1 {
				settings = append(settings, n.setting)
			}
		}
		if len(settings) > 0 {
			slices.Sort(settings)
			out = append(out, overlap{entry, [][]string{slices.Compact(settings)}, []*holdings{h}})
		}
	}
	return out
}

// twiceWithCargo returns the names that an entry gets twice with what the wagons of its path
// use, which a target brings to it.
func (f *file) twiceWithCargo(entry string) []overlap {
	mine := f.holdings(entry)
	all, cargo := mine.overlapIn(entry), f.cargo(entry)
	if cargo != nil {
		var both []string
		for _, id := range slices.Concat(f.uses().of[entry], f.uses().bound[entry]) {
			given := f.givenBy(f.thingOf(id))
			if !f.work.take(1+len(given)) || cargo.has[id] {
				continue
			}
			for _, n := range given {
				if _, there := another(cargo.by[n.setting], n.source); there {
					both = append(both, n.setting)
				}
			}
		}
		if _, there := another(cargo.by[naming.RegionSetting], targetRegion); there && mine.hasTargetRegion() {
			both = append(both, naming.RegionSetting)
		}
		slices.Sort(both)
		all = overlap{entry, [][]string{mine.twice, cargo.twice, slices.Compact(both)}, []*holdings{mine, cargo.holdings}}
	}
	if !slices.ContainsFunc(all.settings, func(names []string) bool { return len(names) > 0 }) {
		return nil
	}
	return []overlap{all}
}
