package resolve

import (
	"cmp"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/naming"
)

// peersSetting has how each wagon is reached that a process calls.
const peersSetting = "CARAVAN_RPC_PEERS"

// settle works out the settings of a unit from what its entry is tied to. The region and the
// keys depend on all of it. They are left out where the entry names something that is not
// there, and not where one of the resources cannot be provided: its mode is known all the same,
// and what is wrong with it hides nothing about the others.
func (p *plan) settle(u *unit, b ties) {
	f := p.t.shared
	facts := naming.RegionFacts{
		Compose: p.t.runtime == definition.RuntimeDockerCompose, Passthrough: p.t.passthrough,
		Stated: p.t.region.known, Anything: u.Kind == UnitServingSide || len(b.secrets) > 0,
	}
	allLocal := true
	u.Settings = []Setting{}
	selectors, split := map[definition.ResourceType]string{}, map[definition.ResourceType]bool{}
	for _, one := range b.resources {
		r, by := f.resources[one.resource], p.provided[one.resource]
		composition, _ := p.t.Composition(one.resource).Get()
		allLocal = allLocal && composition == definition.CompositionLocal
		facts.Anything = facts.Anything || len(r.names) > 0
		facts.LocalBucket = facts.LocalBucket || r.Type == definition.ResourceBucket && composition == definition.CompositionLocal
		facts.ManagedQueue = facts.ManagedQueue || r.Type == definition.ResourceQueue && composition == definition.CompositionManaged
		if by.mode == 0 {
			continue
		}
		for _, d := range by.row.details {
			if !d.amongLocal && d.from != fromRegion {
				u.Settings = append(u.Settings, p.detail(one.resource, r, by, d))
			}
		}
		if by.selector == nil {
			continue
		}
		before, ok := selectors[r.Type]
		if !ok {
			selectors[r.Type] = *by.selector
			u.Settings = append(u.Settings, Setting{
				Name: naming.Selector(string(r.Type)), From: Source{Literal: by.selector},
				value: by.selector, of: delivered{kind: ofSelector, detail: string(r.Type)},
			})
		} else if before != *by.selector && !split[r.Type] {
			split[r.Type] = true // said once, however many differ
			p.lacks = append(p.lacks, lack{u.about(string(r.Type)), lacksOneSelector})
		}
	}
	for _, id := range b.secrets {
		u.Settings = append(u.Settings, Setting{Name: f.secrets[id].setting, Secret: true, From: Source{Secret: id}, of: delivered{kind: ofSecret, id: id}})
	}
	if peers := p.peersOf(u.entry); len(peers) > 0 {
		facts.Anything = true
		u.Settings = append(u.Settings, Setting{Name: peersSetting, From: Source{Peers: peers}, of: delivered{kind: ofPeers}})
	}
	if !b.unsettled {
		p.shared(u, b, naming.RegionsOf(facts), allLocal)
	}
	slices.SortFunc(u.Settings, func(a, b Setting) int { return cmp.Or(cmp.Compare(a.Name, b.Name), a.of.compare(b.of)) })
	u.Settings = slices.CompactFunc(u.Settings, func(a, b Setting) bool { return a.Name == b.Name && a.of == b.of })
}

func (d delivered) compare(e delivered) int {
	return cmp.Or(cmp.Compare(d.kind, e.kind), cmp.Compare(d.id, e.id), cmp.Compare(d.detail, e.detail))
}

// shared adds the settings of a unit that follow from all it uses: its region, that of
// each bucket, and the keys of the local bucket engine.
func (p *plan) shared(u *unit, b ties, regions naming.Regions, allLocal bool) {
	if regions.Own != naming.NoRegion {
		u.Settings = append(u.Settings, p.regionSetting(naming.RegionSetting, regions.Own))
	}
	for _, one := range b.resources {
		r, by := p.t.shared.resources[one.resource], p.provided[one.resource]
		for _, d := range by.row.details {
			switch name := r.name(d.detail).setting; {
			case d.amongLocal && allLocal:
				u.Settings = append(u.Settings, p.detail(one.resource, r, by, d))
			case d.from == fromRegion && regions.Bucket != naming.NoRegion && (regions.Own == naming.NoRegion || name != naming.RegionSetting):
				u.Settings = append(u.Settings, p.regionSetting(name, regions.Bucket))
			}
		}
	}
}

// detail is the setting for one detail of a resource that the resource or the caller gives.
func (p *plan) detail(id string, r ResourceFacts, by provision, d delivery) Setting {
	s := Setting{
		Name: r.name(d.detail).setting, Secret: naming.SecretDetail(string(r.Type), d.detail, by.engine),
		From: Source{Output: id + "." + d.detail}, of: delivered{ofDetail, id, d.detail},
	}
	switch {
	case d.from == fromCaller:
		s.From = Source{Caller: true}
	case by.mode == modeLocal:
		if v, ok := localValue(id, r, by.engine, d.detail); ok {
			s.value, s.constant = &v.value, v.constant
		}
	case r.Type == definition.ResourceSQL && d.detail == "database":
		s.value = &r.database // Caravan creates it under this name
	}
	return s
}

// regionSetting is a setting that holds a region. What it delivers is the region and never
// the bucket, so two buckets with one name for it have one setting.
func (p *plan) regionSetting(name string, region naming.Region) Setting {
	s := Setting{Name: name}
	switch region {
	case naming.RegionOfTarget:
		stated, ok := p.t.region.Get()
		p.unsettled = p.unsettled || !ok
		s.of.kind, s.From.Literal, s.value = ofTargetRegion, &stated, &stated
	case naming.RegionOfCaller:
		s.of.kind, s.From.Caller = ofCallerRegion, true
	case naming.RegionOfEngine:
		fixed := engineRegion
		s.of.kind, s.From.Literal, s.value = ofEngineRegion, &fixed, &fixed
	}
	return s
}

// peersOf returns how each wagon is reached that an entry calls. The code of a serving
// side is that of its provider, so it gets what the provider does.
func (p *plan) peersOf(entry string) map[string]Peer {
	f := p.t.shared
	var peers map[string]Peer
	for _, wagons := range [][]string{f.calls[entry], f.calledByAll} {
		for _, id := range wagons {
			if way, ok := p.ways[id]; ok {
				if peers == nil {
					peers = map[string]Peer{}
				}
				peers[id] = way
			}
		}
	}
	return peers
}
