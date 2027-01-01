package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/definition"
)

// Reach has the entries and the wagons, beside the one that a finding is about, that a
// fix has an effect on. A lead of ReachedID is about one of them.
type Reach struct{ Entries, Wagons List[string] }

// of returns the ids of a kind.
func (r Reach) of(kind Kind) List[string] {
	switch kind {
	case OfEntry:
		return r.Entries
	case OfWagon:
		return r.Wagons
	}
	return List[string]{}
}

// reaching gives fixes what they reach.
func reaching(r Reach, fixes []Fix) []Fix {
	for i := range fixes {
		fixes[i].Reaches = r
	}
	return fixes
}

// reaches holds what was worked out, so that fixes share it.
type reaches struct {
	wagons  map[string]Reach
	named   map[string][]string // the wagons whose service has a name
	engines map[definition.ResourceType]Reach
}

// ofWagon returns what is reached by a change of how a wagon is served: its provider and
// its callers, and the wagons whose service has the same name.
func (c *check) ofWagon(wagon string) Reach {
	if r, ok := c.reaches.wagons[wagon]; ok {
		return r
	}
	var r Reach
	facts, stated := c.facts.wagons[wagon], c.d.Seams[wagon].Callers
	switch {
	case stated == nil:
		r.Entries = listOf(c.facts.entryIDs...)
	case c.work.take(len(stated)):
		// The list as it is written: a fix can be for an item that is no entry.
		entries := slices.Clone(stated)
		if provider, ok := facts.Provider.Get(); ok {
			entries = append(entries, provider)
		}
		r.Entries = listOf(entries...)
	}
	if name, ok := facts.ServiceName.Get(); ok {
		r.Wagons = listOf(c.wagonsNamed(name)...)
	}
	if c.reaches.wagons == nil {
		c.reaches.wagons = map[string]Reach{}
	}
	c.reaches.wagons[wagon] = r
	return r
}

// ofEngines returns what is reached by a change of the engine of a resource: the wagons
// whose service has the name of an engine of its type.
func (c *check) ofEngines(t definition.ResourceType) Reach {
	if r, ok := c.reaches.engines[t]; ok {
		return r
	}
	var wagons []string
	for _, v := range variants[t] {
		if name, ok := localEngines[v]; ok {
			wagons = append(wagons, c.wagonsNamed(name)...)
		}
	}
	if c.reaches.engines == nil {
		c.reaches.engines = map[definition.ResourceType]Reach{}
	}
	r := Reach{Wagons: listOf(wagons...)}
	c.reaches.engines[t] = r
	return r
}

// wagonsNamed returns the wagons whose service has a name.
func (c *check) wagonsNamed(name string) []string {
	if c.reaches.named == nil && c.work.take(len(c.facts.wagonIDs)) {
		c.reaches.named = map[string][]string{}
		for _, id := range c.facts.wagonIDs {
			if own, ok := c.facts.wagons[id].ServiceName.Get(); ok {
				c.reaches.named[own] = append(c.reaches.named[own], id)
			}
		}
	}
	return c.reaches.named[name]
}
