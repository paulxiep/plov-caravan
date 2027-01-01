package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// Who can get the region of a target by what is offered is worked out here. The region comes
// with what an entry gets, as if the queue itself gave it, so an offer or an answer that brings
// an entry a queue or a bucket, or that has one of them provided in another way, can bring it.
//
// That is asked of all that is offered together. So an offer can be withheld for a region that
// would not come in the end, and none is made that gives a name twice.

// coming is what can bring a region.
type coming struct {
	most map[string]modes // by resource, as offers can have it provided
	of   map[string]*mix  // by entry, with all that is offered
	// by are the changes of a composition that can make a resource one that brings a region.
	by map[string][]wanted
	// local are the zones of the targets that are local by default, or can be.
	local zoneSet
}

func newComing() coming {
	return coming{most: map[string]modes{}, of: map[string]*mix{}, by: map[string][]wanted{}}
}

// mostOf returns how a resource can be provided once some of the offers are followed, or none.
func (w *proposals) mostOf(id string) modes {
	if len(w.own)+len(w.over)+len(w.defaults) == 0 {
		return w.f.modesOf(id)
	}
	most, known := w.region.most[id]
	if !known {
		own := []string{textOf(w.f.resource(id)["composition"])}
		for _, p := range w.own[id] {
			own = append(own, p.composition)
		}
		z := w.f.zones()
		var over []zoned
		for _, p := range w.over[id] {
			over = append(over, zoned{z.of[p.target], p.composition})
		}
		most = w.f.modesWith(id, own, over, w.localByDefault())
		w.region.most[id] = most
	}
	return most
}

// localByDefault returns the zones of the targets that are local by default, or can be.
func (w *proposals) localByDefault() zoneSet {
	z := w.f.zones()
	if len(w.defaults) == 0 {
		return z.local
	}
	if w.region.local == nil {
		w.region.local = slices.Clone(z.local)
		if w.f.work.take(z.looks() + len(w.defaults)) {
			for target := range w.defaults {
				w.region.local.add(z.of[target])
			}
		}
	}
	return w.region.local
}

// regions notes the changes of a composition with which a resource can bring a region: those
// after which a bucket is local on some target more, or a queue managed.
func (w *proposals) regions() {
	if len(w.own)+len(w.over)+len(w.defaults) == 0 || len(w.f.section("targets")) == 0 {
		return
	}
	for _, id := range sortedKeys(w.f.section("resources")) {
		if !w.f.work.take(1) {
			return
		}
		as, now, most := "", zoneSet(nil), zoneSet(nil)
		switch w.f.typeOf(id) {
		case "bucket":
			as, now, most = local, w.f.modesOf(id).local, w.mostOf(id).local
		case "queue":
			as, now, most = managed, w.f.modesOf(id).managed, w.mostOf(id).managed
		default:
			continue
		}
		if !w.f.work.take(w.f.zones().looks()) {
			return
		}
		if !most.without(now).any() {
			continue
		}
		for _, needs := range w.leadTo(id, as) {
			w.region.by[id] = append(w.region.by[id], wanted{ofTarget, needs})
		}
	}
}

// leadTo returns the offers after which a resource is provided in one way on some target. Those
// that are many are one way: see localNames.
func (w *proposals) leadTo(id, as string) [][]ref {
	var out [][]ref
	if !w.f.work.take((1 + len(w.own[id])) * (1 + len(w.over[id]))) {
		return nil
	}
	for _, own := range append([]provision{{composition: textOf(w.f.resource(id)["composition"]), by: none}}, w.own[id]...) {
		if own.by != none {
			of := w.f.modesWith(id, []string{own.composition}, nil, w.f.zones().local)
			if as == local && of.local.any() || as == managed && of.managed.any() {
				out = append(out, []ref{own.by})
			}
		}
		if as == local && own.composition == "" && len(w.defaults) > w.overridden()[id] {
			out = append(out, []ref{own.by, w.byDefault(id, own.by != none)})
		}
		var offers []oneOf
		for _, over := range w.over[id] {
			left := over.composition
			if left == "" {
				left = own.composition
			}
			switch {
			case left == as || left == "" && defaultOf(w.f.target(over.target)) == as:
				offers = append(offers, oneOf{over.by, none})
			case left == "" && as == local:
				for _, d := range w.defaults[over.target] {
					offers = append(offers, oneOf{d, over.by})
				}
			}
		}
		if len(offers) > 0 {
			out = append(out, []ref{own.by, w.anyOf(way{offers: offers, late: own.by != none})})
		}
	}
	for i := range out {
		out[i] = slices.DeleteFunc(out[i], func(r ref) bool { return r == none })
	}
	return out
}

// mixAt returns what an entry gets and can get by an offer, as offers can have it provided.
func (w *proposals) mixAt(entry string) *mix {
	m := w.region.of[entry]
	if m == nil {
		of := w.at(entry)
		m = w.f.mixing(w.mostOf, of[:]...)
		w.region.of[entry] = m
	}
	return m
}

// regionComes says whether an entry that does not have the region of a target can get it by what
// is offered, with what the answers to some questions bring.
func (w *proposals) regionComes(entry string, open ...*answering) bool {
	if w.f.holdings(entry).hasTargetRegion() {
		return false
	}
	z := w.f.zones()
	if !w.f.work.take(1 + (1+len(open))*z.looks()) {
		return false
	}
	all := &mix{bucket: z.none(), queue: z.none()}
	all.include(w.mixAt(entry))
	for _, q := range open {
		all.include(q.mix)
	}
	return w.f.ownRegion(all).any()
}

// bringsRegion says whether something can be what brings an entry the region.
func (w *proposals) bringsRegion(entry, id string) bool {
	switch w.f.typeOf(id) {
	case "bucket", "queue":
		return true
	}
	// With credentials the region comes with the first setting of any kind.
	return w.f.zones().passing.any() && !w.f.mixOf(entry).gives
}

// waitForRegion holds what meets the region of a target where the answer to a question can bring
// that to an entry. The author names a queue with the edit itself, so where the entry has the name
// from something else that offer is held, and nothing waits for it.
func (w *judging) waitForRegion(entry string, open []*answering) {
	if !w.regionComes(entry, open...) {
		return
	}
	var by *answering
	for _, q := range open {
		if q.mix.gives && (q.mix.bucket.any() || q.mix.queue.any() || !w.f.mixOf(entry).gives) {
			by = q
		}
	}
	if by == nil {
		return
	}
	held := notRegions(w.f.holdings(entry).by[naming.RegionSetting])
	if len(held) > 0 {
		w.await(w.placed[entry], by.question)
		if by == w.queue {
			c := conflict{cell: cell{entry, naming.RegionSetting}, standing: hasFixedOwner, taker: targetRegion, owners: held}
			if !w.f.work.take(len(w.asks[entry])) {
				return
			}
			for _, r := range w.asks[entry] {
				w.on(r).conflicts = append(w.on(r).conflicts, c)
			}
		}
	}
	meets := func(n name) bool { return n.setting == naming.RegionSetting && !n.source.isRegion() }
	for _, ids := range w.at(entry) {
		for _, id := range ids {
			t := w.f.thingOf(id)
			given, links := w.f.givenBy(t), w.links[entry][id]
			if !w.f.work.take(1 + len(given) + len(w.names[t])) {
				return
			}
			if len(links) > 0 && slices.ContainsFunc(given, meets) {
				w.await(links, by.question)
			}
			for _, n := range w.names[t] {
				if meets(n.name) {
					w.await(n.needs, by.question)
				}
			}
		}
	}
}

// wantRegion says whether some things are offered the name of the region for something else.
func (w *proposals) wantRegion(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool {
		names := w.names[w.f.thingOf(id)]
		w.f.work.take(1 + len(names))
		return slices.ContainsFunc(names, func(n wanted) bool { return n.setting == naming.RegionSetting && !n.source.isRegion() })
	})
}
