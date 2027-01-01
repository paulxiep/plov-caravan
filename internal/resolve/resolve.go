package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/definition"
)

// What a part of a result counts for, in looks. Each keeps the results of one call to a
// size that can be held: some thirty bytes for a step at the most, and mostly fewer.
const (
	workOfUnit     = 15
	workOfSetting  = 15
	workOfResource = 15
	workOfLine     = 5 // a grant, a peer, a wagon, a secret or a delivery
)

// plan is one target while its result is worked out. It reads the facts alone.
type plan struct {
	t    *TargetFacts
	work *work

	provided map[string]provision
	// ways says how each wagon is reached, where that is known.
	ways  map[string]Peer
	units []unit
	lacks []lack
	// unsettled says that a fact which the result would hold is not known. The rule that
	// would settle it has a finding.
	unsettled bool
}

// unit is a unit with the entry whose code it runs, which is its own or, for a serving
// side, that of the provider.
type unit struct {
	Unit
	entry string
}

// about is the subject of what is said of a unit.
func (u unit) about(part string) Subject {
	if u.Kind == UnitServingSide {
		return Subject{Kind: OfWagon, ID: u.Seam, Part: part}
	}
	return Subject{Kind: OfEntry, ID: u.entry, Part: part}
}

// planOf works out what a target gets, as far as the facts settle it.
func planOf(t *TargetFacts, w *work) *plan {
	p := &plan{t: t, work: w, provided: map[string]provision{}, ways: map[string]Peer{}}
	p.provide()
	p.reach()
	p.serve()
	return p
}

// complete says whether there is a result: each fact it holds is known, and each thing that
// the target needs can be provided.
func (p *plan) complete() bool { return !p.unsettled && len(p.lacks) == 0 && !p.work.exhausted() }

// provide looks up how each resource of the definition is provided, used or not.
func (p *plan) provide() {
	ids := p.t.shared.resourceIDs
	if !p.work.take(workOfResource * len(ids)) {
		return
	}
	for _, id := range ids {
		one, lacks := p.t.provisionOf(id)
		for _, what := range lacks {
			p.lacks = append(p.lacks, lack{Subject{Kind: OfResource, ID: id}, what})
		}
		p.unsettled = p.unsettled || one.mode == 0 && len(lacks) == 0
		p.provided[id] = one
	}
}

// reach finds out how each wagon is reached. The address is the name of the unit that
// serves it, and the same for every caller.
func (p *plan) reach() {
	f := p.t.shared
	if !p.work.take(len(f.wagonIDs)) {
		return
	}
	for _, id := range f.wagonIDs {
		serving, ok := p.t.Serving(id).Get()
		// The result names the provider and the callers also where nothing else reads them.
		if w := f.wagons[id]; !ok || !w.Provider.known || !w.Callers.known {
			p.unsettled = true
			continue
		}
		way := Peer{Mode: "http"}
		switch serving.Side {
		case NoSide:
			way.Mode = "inproc"
		case DerivedSide:
			// The place of an unknown name is not known either.
			name, known := f.wagons[id].ServiceName.Get()
			if !known {
				p.unsettled = true
				continue
			}
			way.Address = name
			if placement, _ := p.t.WagonPlacement(id).Get(); placement == definition.WagonFunction {
				way.Mode = "function"
			}
		case ProviderSide:
			// The provider's entry is what answers, wherever the wagon is placed.
			way.Address, _ = f.wagons[id].Provider.Get()
			if !p.t.Holds(way.Address) {
				p.lacks = append(p.lacks, lack{Subject{Kind: OfWagon, ID: id}, lacksServingUnit})
				continue
			}
		}
		p.ways[id] = way
	}
}

// serve makes the units: the entries on the target, and then the serving sides, each in
// the order of their ids.
func (p *plan) serve() {
	f := p.t.shared
	if !p.work.take(len(p.t.entryIDs) + len(p.t.serving)) {
		return
	}
	for _, id := range p.t.entryIDs {
		placement, ok := p.t.EntryPlacement(id).Get()
		p.unsettled = p.unsettled || !ok
		if !p.add(unit{Unit{Name: id, Kind: UnitEntry, Placement: string(placement)}, id}) {
			return
		}
	}
	for _, id := range p.t.sides() {
		name, ok := f.wagons[id].ServiceName.Get()
		p.unsettled = p.unsettled || !ok
		placement, _ := p.t.WagonPlacement(id).Get()
		provider, _ := f.wagons[id].Provider.Get()
		side := Unit{Name: name, Kind: UnitServingSide, Seam: id, Placement: string(placement), Role: "serve:" + id}
		if !p.add(unit{side, provider}) {
			return
		}
	}
}

// add gives a unit what its entry is tied to, and says whether the call may go on.
func (p *plan) add(u unit) bool {
	b := p.t.shared.entries[u.entry].ties
	calls := len(p.t.shared.calls[u.entry]) + len(p.t.shared.calledByAll)
	settings := 2 + len(b.secrets) // the region and the wagons that it calls
	grants := 0
	if !p.work.take(1 + len(b.resources)) {
		return false
	}
	for _, one := range b.resources {
		settings += 1 + len(p.provided[one.resource].row.details)
		grants += len(one.access)
	}
	if !p.work.take(workOfUnit + workOfSetting*settings + workOfLine*(grants+calls)) {
		return false
	}
	p.unsettled = p.unsettled || b.unsettled || b.unclear
	if path, stated := p.t.shared.entries[u.entry].Code.value.Path(); stated {
		u.CodeSet = &path
	}
	u.Grants = p.grantsOf(b)
	p.settle(&u, b)
	p.units = append(p.units, u)
	return true
}

// result puts the parts together. It is asked for only once the plan is complete.
func (p *plan) result() *Resolved {
	f, t := p.t.shared, p.t
	out := &Resolved{
		Target: t.id, Kind: t.runtime,
		Units: []Unit{}, Resources: []UnitResource{}, Seams: []UnitSeam{}, Secrets: []UnitSecret{}, Deliveries: []Delivery{},
	}
	if !p.work.take(len(p.units) + workOfLine*(len(f.wagonIDs)+len(f.secretIDs))) {
		return nil
	}
	readers := map[string][]string{}
	for _, u := range p.units {
		out.Units = append(out.Units, u.Unit)
		b := f.entries[u.entry].ties
		if !p.work.take(len(b.secrets) + workOfLine*len(b.messages)) {
			return nil
		}
		for _, secret := range b.secrets {
			readers[secret] = append(readers[secret], u.Name)
		}
		if u.Kind != UnitEntry {
			continue // the messages go to the entry
		}
		by := "target"
		if u.Placement == string(definition.EntryExternal) {
			by = "caller"
		}
		for _, m := range b.messages {
			out.Deliveries = append(out.Deliveries, Delivery{Queue: m.queue, Unit: u.Name, Batch: m.batch, By: by})
		}
	}
	for _, id := range f.resourceIDs { // counted when they were looked up
		r, one := f.resources[id], p.provided[id]
		properties := map[string]string{}
		if r.Type == definition.ResourceSQL {
			properties["database"] = r.database
		}
		out.Resources = append(out.Resources, UnitResource{Name: id, Type: r.Type, Variant: one.engine, Composition: one.composition, Properties: properties})
	}
	for _, id := range f.wagonIDs {
		w := f.wagons[id]
		if !p.work.take(w.Callers.value.Len()) {
			return nil
		}
		callers := []string{}
		on, _ := t.Callers(id)
		for caller := range on {
			callers = append(callers, caller)
		}
		slices.Sort(callers)
		placement, _ := t.WagonPlacement(id).Get()
		out.Seams = append(out.Seams, UnitSeam{Interface: id, Provider: w.Provider.value, Placement: string(placement), Callers: callers})
	}
	for _, id := range f.secretIDs {
		s := f.secrets[id]
		read := append([]string{}, readers[id]...)
		slices.Sort(read)
		out.Secrets = append(out.Secrets, UnitSecret{Name: id, From: string(s.from), ID: s.id, Readers: read})
	}
	return out
}

// resolve works out what a target gets, and checks the names of its settings. Those are
// checked also where there is no result, as far as they are known: what cannot be provided
// hides no fault of another thing.
func (c *check) resolve(t *TargetFacts) {
	if !c.work.take(1) {
		return
	}
	p := planOf(t, c.work)
	c.settingsOfUnits(p)
	c.namesOfBuckets(p)
	if len(p.lacks) > 0 {
		c.lacks[t.id] = p.lacks
	}
	if p.complete() {
		if r := p.result(); r != nil {
			c.built[t.id] = r
		}
	}
}
