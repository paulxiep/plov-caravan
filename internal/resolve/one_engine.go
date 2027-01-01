package resolve

import (
	"cmp"
	"maps"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/edit"
)

// The ways out for a process that has two engines for one type. Resources are shared, so each
// way is held against all that run on the target. What that takes is worked out once for a
// target, and not by each process again.

// oneEngine makes what a unit uses of a type alike: the same local engine for all, or all
// managed. Where that would take many changes there is no fix. Nor is one offered that leaves
// another process with two engines, of which one is what was changed: what is then done for that
// one could undo it. So each fix settles all that use what it changes, and no later one has a
// reason to change that again.
func oneEngine(c *check, t *TargetFacts, in instance) ways {
	var managed []string
	engines := map[definition.Variant][]string{} // the local ones of each
	kind := definition.ResourceType(in.id)
	for _, one := range c.facts.entries[in.about.ID].ties.resources {
		if !c.work.take(1) {
			return ways{}
		}
		if c.facts.resources[one.resource].Type != kind {
			continue
		}
		switch by, _ := t.provisionOf(one.resource); by.mode {
		case modeLocal:
			engine := definition.Variant(by.engine)
			engines[engine] = append(engines[engine], one.resource)
		case modeSupplied, modeProvisioned:
			managed = append(managed, one.resource)
		}
	}
	var out ways
	offer := func(others []string, how definition.Composition, to string, engine func(string) definition.Variant) {
		if len(others) == 0 || len(others) > maxNamed {
			return
		}
		splits := c.splits(t, kind, others, to)
		// A rule refuses a target that passes credentials and has nothing to pass them for.
		unpassed := how == definition.CompositionLocal && t.passthrough && c.composed(t).managed <= len(others)
		out.splits, out.unpassed = out.splits || splits, out.unpassed || unpassed
		if splits || unpassed {
			return
		}
		var edits []edit.Edit
		for i, id := range others {
			edits = append(edits, c.composing(t, id, how, engine(id), i == 0)...)
		}
		fix := nearest(listOf(effectsOf.OneEngine...), leadsOf.OneEngine, edits...)
		fix.Reaches = c.ofEngines(kind)
		out.fixes = append(out.fixes, fix)
	}
	locals := slices.Sorted(maps.Keys(engines))
	if len(managed) == 0 {
		for _, engine := range locals {
			var others []string
			for _, other := range locals {
				if other != engine {
					others = append(others, engines[other]...)
				}
			}
			offer(others, "", string(engine), func(string) definition.Variant { return engine })
		}
		return out
	}
	var all []string
	for _, engine := range locals {
		all = append(all, engines[engine]...)
	}
	offer(all, definition.CompositionManaged, modes[kind][modeProvisioned].managed, func(string) definition.Variant { return "" })
	if len(locals) == 1 {
		// The engine of one that was managed is stated where it would be another. What the target
		// states of it acts again once it is local.
		offer(managed, definition.CompositionLocal, string(locals[0]), func(id string) definition.Variant {
			if cmp.Or(t.overrides[id].variant, c.facts.resources[id].variant, variants[kind][0]) == locals[0] {
				return ""
			}
			return locals[0]
		})
	}
	return out
}

// splits says whether another engine for some resources of a target leaves a process there that
// uses one of them with two engines.
func (c *check) splits(t *TargetFacts, kind definition.ResourceType, resources []string, engine string) bool {
	along := c.alongWith(t, kind, engine)
	for _, id := range resources {
		if !c.work.take(1 + len(along[id])) {
			return true
		}
		for _, other := range along[id] {
			if !slices.Contains(resources, other) {
				return true
			}
		}
	}
	return false
}

// alongKey is an engine for a type on a target.
type alongKey struct {
	target string
	kind   definition.ResourceType
	engine string
}

// alongWith returns for each resource of a type that has another engine on a target than a given
// one which would have to change along with it: those with another engine too that some process
// there uses beside it. A resource is among its own. Of more than a fix names there is one more,
// and not all.
func (c *check) alongWith(t *TargetFacts, kind definition.ResourceType, engine string) map[string][]string {
	k := alongKey{t.id, kind, engine}
	along, ok := c.along[k]
	if ok {
		return along
	}
	along = map[string][]string{}
	if c.along == nil {
		c.along = map[alongKey]map[string][]string{}
	}
	c.along[k] = along
	for _, entry := range c.support.running(t) {
		ties := c.facts.entries[entry].ties.resources
		if !c.work.take(1 + len(ties)) {
			break
		}
		var others []string
		for _, one := range ties {
			if c.facts.resources[one.resource].Type != kind {
				continue
			}
			if by, _ := t.provisionOf(one.resource); by.mode != 0 && by.engine != engine {
				others = append(others, one.resource)
			}
		}
		// What is said of each is no longer than this, however many there are.
		few := others[:min(len(others), maxNamed+1)]
		if !c.work.take(len(others) * len(few)) {
			break
		}
		for _, id := range others {
			for _, other := range few {
				if len(along[id]) <= maxNamed && !slices.Contains(along[id], other) {
					along[id] = append(along[id], other)
				}
			}
		}
	}
	return along
}

// composition is what a target comes to by all that it states of its resources.
type composition struct {
	managed int // how many resources are managed on it
	// engines says that it gives one a local engine and does not say how that one is provided.
	engines bool
}

// composed looks at what a target states of its resources once, however many fixes ask.
func (c *check) composed(t *TargetFacts) composition {
	if of, ok := c.compositions[t.id]; ok {
		return of
	}
	var of composition
	if c.work.take(1 + 2*len(t.overrides)) {
		of.managed = t.managed()
		for id, o := range t.overrides {
			r := c.facts.resources[id]
			of.engines = of.engines || o.variant != "" && o.composition == "" && r.composition == "" && localEngineOnly[r.Type]
		}
	}
	if c.compositions == nil {
		c.compositions = map[string]composition{}
	}
	c.compositions[t.id] = of
	return of
}
