package fate

import (
	"slices"
	"strings"
)

// How the targets provide the resources is worked out here for all targets at once. What an
// entry gets of a resource can depend on the other resources that it uses, on one and the same
// target, so sums over the targets do not answer that. Targets that are alike in all that it
// depends on are one zone. Files have few of them, and one question is asked of all zones
// together.

// zoneSet is a set of zones, as bits.
type zoneSet []uint64

func (z zoneSet) add(i int) { z[i/64] |= 1 << (i % 64) }

func (z zoneSet) drop(i int) { z[i/64] &^= 1 << (i % 64) }

func (z zoneSet) has(i int) bool { return z[i/64]>>(i%64)&1 != 0 }

func (z zoneSet) any() bool { return slices.ContainsFunc(z, func(w uint64) bool { return w != 0 }) }

// meets says whether two sets have a zone in common.
func (z zoneSet) meets(other zoneSet) bool {
	for i, w := range z {
		if w&other[i] != 0 {
			return true
		}
	}
	return false
}

// include adds the zones that all of some sets have.
func (z zoneSet) include(of ...zoneSet) {
	for i := range z {
		all := ^uint64(0)
		for _, other := range of {
			all &= other[i]
		}
		z[i] |= all
	}
}

// both returns the zones that all of some sets have.
func both(first zoneSet, others ...zoneSet) zoneSet {
	out := slices.Clone(first)
	for i := range out {
		for _, other := range others {
			out[i] &= other[i]
		}
	}
	return out
}

func (z zoneSet) without(other zoneSet) zoneSet {
	out := slices.Clone(z)
	for i := range out {
		out[i] &^= other[i]
	}
	return out
}

// zones are those of a file.
type zones struct {
	count int
	of    map[string]int // by target
	// plain are the compose files that no credentials are passed to, passing those with
	// credentials, and cloud the targets of the cloud provider.
	plain, passing, cloud zoneSet
	// local and managed are the zones by the default of their targets.
	local, managed zoneSet
	// regional are the zones whose targets have a region of their own.
	regional zoneSet
	over     map[string][]zoned // what the targets state for a resource
	// every are the zones of the targets that list no entries, and so have each. placing has
	// the zones of those that list an entry.
	every   zoneSet
	placing map[string]zoneSet
	modes   map[string]modes       // by resource
	mixes   map[string]*mix        // by entry
	mixed   map[string]*mix        // by entry, with all that it uses: see besideOf
	regions map[string]plainRegion // by entry
	members members
}

// zoned is a composition that the targets of a zone state for a resource.
type zoned struct {
	zone        int
	composition string
}

// modes are the zones in which a resource is local, and those in which it is managed.
type modes struct{ local, managed zoneSet }

// mix is how the zones provide what some ids stand for, together.
type mix struct {
	bucket zoneSet // one of them is a bucket of the local engine
	queue  zoneSet // one of them is a managed queue
	gives  bool    // one of them gives a setting
	// managed and foreign are the zones where one of them is managed, or is not local. They are
	// worked out only where they are asked for.
	managed, foreign zoneSet
}

// include puts another one to it.
func (m *mix) include(other *mix) {
	m.bucket.include(other.bucket)
	m.queue.include(other.queue)
	m.gives = m.gives || other.gives
}

func (z *zones) none() zoneSet { return make(zoneSet, (z.count+63)/64) }

func (z *zones) all() zoneSet {
	out := z.none()
	for i := range z.count {
		out.add(i)
	}
	return out
}

// looks is what it costs to look at a set once. Eight words of it take no longer than one look
// at anything else.
func (z *zones) looks() int { return 1 + z.count/(8*64) }

// targetLike is all of a target that what it gives an entry depends on.
type targetLike struct {
	kind, byDefault, over string
	hasRegion             bool
}

// zones works them out. A file with no target is read as one with a plain compose file that
// every entry is in.
func (f *file) zones() *zones {
	if f.zonesKnown != nil {
		return f.zonesKnown
	}
	z := &zones{of: map[string]int{}, over: map[string][]zoned{}, placing: map[string]zoneSet{}, modes: map[string]modes{}, mixes: map[string]*mix{}, mixed: map[string]*mix{}, regions: map[string]plainRegion{}, members: newMembers()}
	f.zonesKnown = z
	targets := f.section("targets")
	first, alike := []string{}, map[targetLike]int{}
	for _, id := range sortedKeys(targets) {
		target := f.target(id)
		stated := mapOf(target["composition"])
		if !f.work.take(1 + len(stated)) {
			break
		}
		key := targetLike{kind: kindOf(target), byDefault: defaultOf(target), hasRegion: hasRegion(target)}
		if len(stated) > 0 { // most targets state nothing, and cost nothing here
			var over strings.Builder
			for _, resource := range sortedKeys(stated) {
				if c := overriding(target, resource); c != "" {
					over.WriteString("\n" + at(resource, c))
				}
			}
			key.over = over.String()
		}
		number, known := alike[key]
		if !known {
			number = len(first)
			alike[key], first = number, append(first, id)
		}
		z.of[id] = number
	}
	z.count = max(1, len(first))
	z.plain, z.passing, z.cloud, z.local, z.managed, z.every, z.regional = z.none(), z.none(), z.none(), z.none(), z.none(), z.none(), z.none()
	if !f.work.take(7 * z.looks()) {
		return z
	}
	if len(targets) == 0 {
		z.plain.add(0)
		z.local.add(0)
		z.every.add(0)
		return z
	}
	for number, id := range first {
		target := f.target(id)
		map[string]zoneSet{compose: z.plain, passed: z.passing, aws: z.cloud}[kindOf(target)].add(number)
		if hasRegion(target) {
			z.regional.add(number)
		}
		switch defaultOf(target) {
		case local:
			z.local.add(number)
		case managed:
			z.managed.add(number)
		}
		stated := mapOf(target["composition"])
		if !f.work.take(1 + len(stated)) {
			return z
		}
		for _, resource := range sortedKeys(stated) {
			if c := overriding(target, resource); c != "" {
				z.over[resource] = append(z.over[resource], zoned{number, c})
			}
		}
	}
	for _, id := range sortedKeys(targets) {
		target := f.target(id)
		at := z.of[id]
		z.members.all[at] = keep(z.members.all[at], id)
		entries, states := target["entries"]
		if !states {
			z.every.add(z.of[id])
			z.members.open[at] = keep(z.members.open[at], id)
			continue
		}
		placed := mapOf(entries)
		if !f.work.take(1 + 2*len(placed)) {
			return z
		}
		for entry := range placed {
			in := listedAt{entry, at}
			z.members.listing[in] = keep(z.members.listing[in], id)
			if z.placing[entry] == nil {
				if !f.work.take(z.looks()) {
					return z
				}
				z.placing[entry] = z.none()
			}
			z.placing[entry].add(z.of[id])
		}
	}
	return z
}

// passed is the kind of a target that is a compose file with credentials.
const passed = "passed"

// kindOf returns what a target is for the settings on it: a compose file, one with
// credentials, or a target of the cloud provider. A runtime that is none is taken for a
// compose file, which the author can still make it.
func kindOf(target map[string]any) string {
	switch runtime := runtimeOf(target); {
	case runtime == fargate || runtime == aws:
		return aws
	case passes(target):
		return passed
	}
	return compose
}

// modesOf returns how a resource is provided.
func (f *file) modesOf(id string) modes {
	z := f.zones()
	known, there := z.modes[id]
	if !there {
		known = f.modesWith(id, []string{textOf(f.resource(id)["composition"])}, nil, z.local)
		z.modes[id] = known
	}
	return known
}

// modesWith returns how a resource can be provided when it states one of some compositions
// itself, or none for "", where its targets state what they do now or some more, and with some
// zones that are local by default.
func (f *file) modesWith(id string, own []string, more []zoned, byDefault zoneSet) modes {
	z := f.zones()
	out := modes{z.none(), z.none()}
	if len(f.section("targets")) == 0 {
		// Nothing says how it is provided, so it is local unless it says that it is not.
		for _, c := range own {
			if c == managed {
				out.managed.add(0)
			} else {
				out.local.add(0)
			}
		}
		return out
	}
	free := z.all()
	if !f.work.take(z.looks()*(1+len(own)) + len(z.over[id]) + len(more)) {
		return out
	}
	for _, o := range z.over[id] {
		free.drop(o.zone)
	}
	for _, o := range more {
		if o.composition == "" {
			free.add(o.zone)
		}
	}
	for _, over := range [][]zoned{z.over[id], more} {
		for _, o := range over {
			switch o.composition {
			case local:
				out.local.add(o.zone)
			case managed:
				out.managed.add(o.zone)
			}
		}
	}
	for _, c := range own {
		switch c {
		case local:
			out.local.include(free)
		case managed:
			out.managed.include(free)
		case "":
			out.local.include(free, byDefault)
			out.managed.include(free, z.managed)
		}
	}
	return out
}

// mixing puts together what some ids stand for, with a way to say how each is provided. Only
// the buckets and the queues are looked at in each zone.
func (f *file) mixing(modesOf func(id string) modes, ids ...[]string) *mix {
	z := f.zones()
	m := &mix{bucket: z.none(), queue: z.none()}
	for _, ids := range ids {
		for _, id := range ids {
			if !f.work.take(1) {
				return m
			}
			m.gives = m.gives || len(f.givenBy(f.thingOf(id))) > 0
			kind := f.typeOf(id)
			if kind != "bucket" && kind != "queue" {
				continue
			}
			if !f.work.take(z.looks()) {
				return m
			}
			if of := modesOf(id); kind == "bucket" {
				m.bucket.include(of.local)
			} else {
				m.queue.include(of.managed)
			}
		}
	}
	return m
}

// mixOf returns how the zones provide what an entry gets now.
func (f *file) mixOf(entry string) *mix {
	z := f.zones()
	if z.mixes[entry] == nil {
		z.mixes[entry] = f.mixing(f.modesOf, f.uses().of[entry], f.uses().bound[entry])
	}
	return z.mixes[entry]
}

// besideOf returns the same with all resources of the entry.
func (f *file) besideOf(entry string) *mix {
	z := f.zones()
	if known := z.mixed[entry]; known != nil {
		return known
	}
	m := *f.mixOf(entry)
	m.managed, m.foreign = z.none(), z.none()
	z.mixed[entry] = &m
	for _, ids := range [][]string{f.uses().of[entry], f.uses().bound[entry]} {
		for _, id := range ids {
			if deliveries[f.typeOf(id)] == nil && f.typeOf(id) != "kv" {
				f.work.take(1)
				continue // a secret, or what no target provides
			}
			if !f.work.take(z.looks()) {
				return &m
			}
			of := f.modesOf(id)
			m.managed.include(of.managed)
			for i := range m.foreign {
				m.foreign[i] |= ^of.local[i]
			}
		}
	}
	return &m
}

// zonesWith returns the zones of the targets that have an entry. One that a target lists has a
// place there, whatever placement is written.
func (f *file) zonesWith(entry string) zoneSet {
	z := f.zones()
	f.work.take(z.looks())
	out := slices.Clone(z.every)
	if placed := z.placing[entry]; placed != nil {
		out.include(placed)
	}
	return out
}

// deliveredTo returns the zones in which an entry gets a detail of a resource that it uses, under
// whatever name that has. The keys of a local bucket come only where all that the entry uses is
// local. A managed bucket has no endpoint, and one that whoever runs the compose file supplies has
// no region either. A target of the cloud provider has each resource managed, whatever is written
// so far.
func (f *file) deliveredTo(entry, id, detail string) zoneSet {
	return f.deliveredIn(f.zonesWith(entry), entry, id, detail)
}

// deliveredIn returns the same for an entry that is on the targets of some zones.
func (f *file) deliveredIn(on zoneSet, entry, id, detail string) zoneSet {
	z := f.zones()
	looks := map[string]int{"endpoint": 2, "access_key_id": 3, "secret_access_key": 3, regionDetail: 4}[detail]
	if f.typeOf(id) != "bucket" || looks == 0 || !f.work.take(looks*z.looks()) {
		return on
	}
	of := f.modesOf(id)
	switch detail {
	case "endpoint":
		return both(on, of.local).without(z.cloud)
	case "access_key_id", "secret_access_key":
		return both(on, of.local).without(z.cloud).without(f.besideOf(entry).foreign)
	case regionDetail:
		out := z.none()
		out.include(z.cloud)
		out.include(of.local)
		out.include(z.passing, of.managed)
		return both(on, out)
	}
	return on
}
