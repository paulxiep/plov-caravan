package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// A compose file can give an entry a region that is not that of a bucket: the one of the target,
// or of whoever runs it. That is a source of a setting name like any other, but it comes from
// no resource, no secret and no offer. Whether an entry has it now is asked here, and what can
// bring it in change_region.go.

// regionDetail is the detail of a bucket that is a region.
const regionDetail = "region"

// targetRegion is the source of the region that a target gives an entry by itself. Whether the
// target states it or whoever runs the target supplies it makes no difference to the name.
var targetRegion = source{"targets", "", regionDetail}

// ofTarget is the name that this region has.
var ofTarget = name{naming.RegionSetting, targetRegion}

// isRegion says whether a source gives a region. On one target all buckets of an entry have one
// region, and under naming.RegionSetting that is also the one that the target gives. So under
// one name all of these are one source.
func (s source) isRegion() bool {
	return s.detail == regionDetail && (s.section == "resources" || s == targetRegion)
}

// is says whether two sources are one.
func (s source) is(other source) bool { return s == other || s.isRegion() && other.isRegion() }

func (n name) is(other name) bool { return n.setting == other.setting && n.source.is(other.source) }

// ownRegion returns the zones in which a target gives a region of its own to an entry that gets
// what is in a mix.
func (f *file) ownRegion(m *mix) zoneSet {
	z := f.zones()
	out := z.none()
	if f.work.take(3 * z.looks()); !m.gives {
		return out
	}
	gives := func(passthrough, bucket, queue bool) bool {
		return naming.RegionsOf(naming.RegionFacts{Compose: true, Passthrough: passthrough, Anything: true, LocalBucket: bucket, ManagedQueue: queue}).Own != naming.NoRegion
	}
	for _, of := range []struct {
		zones       zoneSet
		passthrough bool
	}{{z.plain, false}, {z.passing, true}} {
		// Which of the two facts it takes is asked, and not known here.
		in := []zoneSet{of.zones}
		if !gives(of.passthrough, false, true) {
			in = append(in, m.bucket)
		}
		if !gives(of.passthrough, true, false) {
			in = append(in, m.queue)
		}
		if gives(of.passthrough, true, true) {
			out.include(in...)
		}
	}
	return out
}

// plainRegion are the zones in which an entry that is on them has its region as naming.RegionSetting.
// Each bucket of an entry has the same region on a target, so it is no matter which one gives it.
type plainRegion struct {
	own zoneSet // the target gives it; nil where none does
	any zoneSet // that, or one of several buckets whose region has that name; nil where none does
}

// plainRegionOf works that out once for an entry, on the targets that have it and on all others. Most
// entries have one bucket at most, which has no other one beside it, and nothing is kept for those.
func (f *file) plainRegionOf(entry string) plainRegion {
	z := f.zones()
	several := f.uses().types[use{entry, "bucket"}] > 1
	if !several && !f.canHaveRegion(entry) {
		return plainRegion{}
	}
	if known, there := z.regions[entry]; there {
		return known
	}
	var r plainRegion
	if f.canHaveRegion(entry) {
		if own := f.ownRegion(f.mixOf(entry)); own.any() {
			r.own, r.any = own, own
		}
	}
	if several {
		for _, ids := range [][]string{f.uses().of[entry], f.uses().bound[entry]} {
			f.work.take(len(ids))
			for _, id := range ids {
				if f.typeOf(id) != "bucket" || !slices.ContainsFunc(f.givenBy(thing{"resources", id}), name{naming.RegionSetting, source{"resources", id, regionDetail}}.is) {
					continue
				}
				if !f.work.take(2 * z.looks()) {
					break
				}
				in := f.deliveredIn(z.all(), entry, id, regionDetail)
				if r.any != nil {
					in.include(r.any)
				}
				r.any = in
			}
		}
	}
	z.regions[entry] = r
	return r
}

// getsRegion says whether a target gives an entry the region now, whether the map of that target
// lists the entry or not.
func (f *file) getsRegion(entry string) bool {
	return f.canHaveRegion(entry) && f.ownRegion(f.mixOf(entry)).any()
}

// canHaveRegion says no of most entries, so that their resources are not looked at.
func (f *file) canHaveRegion(entry string) bool {
	types := f.uses().types
	return f.zones().passing.any() || types[use{entry, "bucket"}] > 0 && types[use{entry, "queue"}] > 0
}

func (h *holdings) hasTargetRegion() bool {
	return slices.Contains(h.by[naming.RegionSetting], targetRegion)
}

// notRegions returns those of some sources that are something else.
func notRegions(sources []source) []source {
	return slices.DeleteFunc(slices.Clone(sources), source.isRegion)
}

// getsFrom says whether an entry gets a name from a source on some target, and not only can: a
// target that leaves the entry out gives it nothing, and some details of a bucket are not given
// everywhere. A resource that the entry does not use yet counts as what it can get, and of anything
// else no more is asked.
func (f *file) getsFrom(entry, setting string, s source) bool {
	switch {
	case s == targetRegion:
		return setting == naming.RegionSetting && both(f.zonesWith(entry), f.ownRegion(f.mixOf(entry))).any()
	case s.section == "resources":
		return f.uses().gets(entry, s.id) && f.deliveredTo(entry, s.id, s.detail).any()
	}
	return true
}

// gets says whether an entry gets a resource, by "uses" or by a trigger.
func (u *useFacts) gets(entry, id string) bool {
	return u.pairs[use{entry, id}] || u.boundPairs[use{entry, id}]
}
