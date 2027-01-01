package fate

import (
	"math/bits"
	"slices"
)

// Which targets are in a zone is noted once, while the zones are worked out. What is told names a
// few of them at most, so a few of each are kept and no more, and nothing that is told looks at all
// targets again.

// mostKept is how many targets or entries of one kind are kept: more than are ever listed.
const mostKept = 12

type listedAt struct {
	entry string
	zone  int
}

// members are the first targets, by name, of each zone.
type members struct {
	all map[int][]string
	// open are those that list no entries, and so have each. listing are those that list an entry.
	open    map[int][]string
	listing map[listedAt][]string
}

func newMembers() members {
	return members{map[int][]string{}, map[int][]string{}, map[listedAt][]string{}}
}

// keep puts one more to those that are kept, if there is room.
func keep(few []string, id string) []string {
	if len(few) < mostKept {
		few = append(few, id)
	}
	return few
}

// hasRegion says whether a target has a region of its own. With credentials it has to have one. If it
// has none, the region that a managed queue needs is that of whoever runs the compose file.
func hasRegion(target map[string]any) bool {
	return kindOf(target) != compose || !isEmpty(target["region"])
}

// targetsWith returns the first targets of some zones that have an entry.
func (f *file) targetsWith(entry string, in zoneSet) []string {
	m := &f.zones().members
	return m.first(in, func(zone int) [][]string { return [][]string{m.open[zone], m.listing[listedAt{entry, zone}]} })
}

// targetsIn returns the first targets of some zones, whether they have an entry or not.
func (f *file) targetsIn(in zoneSet) []string {
	m := &f.zones().members
	return m.first(in, func(zone int) [][]string { return [][]string{m.all[zone]} })
}

// first puts together what is kept of some zones, and stops when that is enough.
func (*members) first(in zoneSet, of func(zone int) [][]string) []string {
	var out []string
	for i, word := range in {
		for ; word != 0; word &= word - 1 {
			for _, few := range of(i*64 + bits.TrailingZeros64(word)) {
				out = append(out, few...)
			}
			if len(out) >= mostKept {
				return out[:mostKept]
			}
		}
	}
	slices.Sort(out)
	return out
}
