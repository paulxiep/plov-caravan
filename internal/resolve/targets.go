package resolve

import (
	"iter"
	"maps"
	"slices"

	"github.com/paulxiep/caravan/definition"
)

// TargetFacts are the facts of one target. A definition can have many targets and
// many entries, so what holds for an entry, a wagon or a resource on a target is
// worked out when it is asked for, from what the target itself states and the
// facts that all targets share. The answer is the same each time.
type TargetFacts struct {
	id      string
	runtime definition.Runtime
	shared  *Facts

	entriesStated bool
	entryIDs      []string // sorted, of the entries on the target
	entries       map[string]definition.EntryPlacement
	wagons        map[string]definition.WagonPlacement
	serving       map[string]Fact[Serving] // of the wagons the target places

	region      Fact[string]
	passthrough bool
	backend     Fact[Backend]

	composition definition.Composition // the default, empty when not stated
	overrides   map[string]override
}

// Backend is where the state of what a target creates is kept, as it takes effect: what the
// target leaves out has its default.
type Backend struct{ Bucket, LockTable, Region, Key string }

func (t *TargetFacts) backendOf(name string, stated *definition.Backend) Fact[Backend] {
	from := Origin{at("targets", t.id, "backend"), stated != nil}
	if stated == nil {
		return notKnown[Backend](from)
	}
	b := Backend{Bucket: stated.Bucket, LockTable: stated.LockTable, Region: t.region.value, Key: name + "/" + t.id + ".tfstate"}
	switch {
	case stated.Region != nil:
		b.Region = *stated.Region
	case !t.region.known:
		return notKnown[Backend](from) // the target owes a region, and nothing stands in for it
	}
	if stated.Key != nil {
		b.Key = *stated.Key
	}
	return known(b, from)
}

// override is what a target states of one resource. A member it does not state is
// empty.
type override struct {
	composition definition.Composition
	variant     definition.Variant
	object      bool // written as a map, and not as a composition alone
}

func overrideOf(o definition.CompositionOverride) override {
	if o.Detail == nil {
		return override{composition: o.Composition}
	}
	out := override{object: true}
	if o.Detail.Mode != nil {
		out.composition = *o.Detail.Mode
	}
	if o.Detail.Variant != nil {
		out.variant = *o.Detail.Variant
	}
	return out
}

// deriveTargets derives the facts of the selected targets. What a target says of
// something the definition does not have is left out: a rule refuses it.
func (f *Facts) deriveTargets(d *definition.Definition, selected []string, w *work) {
	for _, id := range selected {
		facts := f.targetFacts(d, id, w)
		if facts == nil {
			return
		}
		f.targets[id] = facts
	}
}

// targetFacts derives the facts of one target, selected or not. It returns nil when the work
// has run out.
func (f *Facts) targetFacts(d *definition.Definition, id string, w *work) *TargetFacts {
	t := d.Targets[id]
	if !w.take(1 + len(t.Entries) + len(t.Seams) + len(t.Composition)) {
		return nil
	}
	facts := &TargetFacts{
		id: id, runtime: t.Runtime, shared: f,
		entriesStated: t.Entries != nil, entryIDs: f.entryIDs,
		entries: only(t.Entries, f.entries), wagons: only(t.Seams, f.wagons),
	}
	if t.Entries != nil {
		facts.entryIDs = sortedKeys(facts.entries)
	}
	if t.DefaultComposition != nil {
		facts.composition = *t.DefaultComposition
	}
	if len(t.Composition) > 0 {
		facts.overrides = map[string]override{}
		for resource, o := range only(t.Composition, f.resources) {
			facts.overrides[resource] = overrideOf(o)
		}
	}
	facts.serving = map[string]Fact[Serving]{}
	for wagon := range facts.wagons {
		facts.serving[wagon] = facts.servingOf(wagon)
	}
	region := Origin{at("targets", id, "region"), t.Region != nil}
	facts.region = notKnown[string](region)
	if t.Region != nil {
		facts.region = known(*t.Region, region)
	}
	facts.passthrough = t.CredsPassthrough != nil && *t.CredsPassthrough
	facts.backend = facts.backendOf(d.Name, t.Backend)
	return facts
}

// only returns a copy of what a map holds for the ids that exist.
func only[V, E any](stated map[string]V, exists map[string]E) map[string]V {
	if len(stated) == 0 {
		return nil
	}
	out := maps.Clone(stated)
	maps.DeleteFunc(out, func(id string, _ V) bool { _, ok := exists[id]; return !ok })
	return out
}

// ID returns the id of the target.
func (t *TargetFacts) ID() string { return t.id }

// Runtime returns the kind of the target.
func (t *TargetFacts) Runtime() definition.Runtime { return t.runtime }

// Region returns the region of the cloud provider that the target states. It has no
// default, so it is not known where none is stated. The fixed region of the local bucket
// engine is not this one.
func (t *TargetFacts) Region() Fact[string] { return t.region }

// Backend returns where the state of what the target creates is kept, and false where the
// target states nothing of it, or where neither it nor the target states a region, which
// breaks a rule.
func (t *TargetFacts) Backend() (Backend, bool) { return t.backend.Get() }

// Entries gives the entries on the target, sorted: those its map lists, or every
// entry when it has no map.
func (t *TargetFacts) Entries() iter.Seq[string] { return slices.Values(t.entryIDs) }

// Holds says whether an entry is on the target.
func (t *TargetFacts) Holds(entry string) bool {
	if t.entriesStated {
		_, ok := t.entries[entry]
		return ok
	}
	_, ok := t.shared.entries[entry]
	return ok
}

// EntryPlacement returns where an entry runs. It is not known for an entry that is
// not on the target, see Holds.
//
// With no map every entry is a container, and what decided it is the map that is
// not there: stating one entry in it would take the others off the target.
func (t *TargetFacts) EntryPlacement(entry string) Fact[definition.EntryPlacement] {
	if !t.entriesStated {
		from := Origin{Pointer: at("targets", t.id, "entries")}
		if !t.Holds(entry) {
			return notKnown[definition.EntryPlacement](from)
		}
		return known(definition.EntryContainer, from)
	}
	placement, stated := t.entries[entry]
	from := Origin{at("targets", t.id, "entries", entry), stated}
	if !slices.Contains(placements[t.runtime].entries, placement) {
		return notKnown[definition.EntryPlacement](from)
	}
	return known(placement, from)
}

// WagonPlacement returns where the serving side of a wagon runs.
func (t *TargetFacts) WagonPlacement(wagon string) Fact[definition.WagonPlacement] {
	placement, stated := t.wagons[wagon]
	from := Origin{at("targets", t.id, "seams", wagon), stated}
	if !stated {
		placement = definition.WagonInProcess
	}
	if !slices.Contains(placements[t.runtime].wagons, placement) {
		return notKnown[definition.WagonPlacement](from)
	}
	return known(placement, from)
}

// Callers gives the callers of a wagon that are on the target, and whether the
// callers are known. They receive the wagon's address. Who serves the wagon does
// not depend on them, see Serving.
func (t *TargetFacts) Callers(wagon string) (iter.Seq[string], bool) {
	callers, ok := t.shared.wagons[wagon].Callers.Get()
	return func(yield func(string) bool) {
		for id := range callers.All() {
			if t.Holds(id) && !yield(id) {
				return
			}
		}
	}, ok
}

// Side is what serves a wagon on a target.
type Side int

const (
	// NoSide says that the wagon runs in its callers.
	NoSide Side = iota + 1
	// DerivedSide says that Caravan derives a serving side from the provider's
	// artifact. It needs what the provider is built from, and not the provider's
	// entry, which need not be on the target.
	DerivedSide
	// ProviderSide says that the provider's own entry serves every caller.
	ProviderSide
)

// Serving is how a wagon is served on a target.
type Serving struct {
	Side Side
	// Peer says that the side is a service which the target adds to those of the
	// compose file, under the wagon's ServiceName.
	Peer bool
}

// Serving returns how a wagon is served. It follows from the wagon's declared
// callers and its placement, and is not known for a wagon placed in process that
// has a caller outside its provider's code. It is decided by the placement.
//
// Everything that asks who serves a wagon asks here.
func (t *TargetFacts) Serving(wagon string) Fact[Serving] {
	if s, ok := t.serving[wagon]; ok {
		return s
	}
	return t.servingOf(wagon)
}

// peers returns the wagons that a service of their own serves, sorted.
func (t *TargetFacts) peers() []string {
	return slices.DeleteFunc(t.sides(), func(wagon string) bool { return !t.serving[wagon].value.Peer })
}

// sides returns the wagons that a serving side of their own serves, sorted.
func (t *TargetFacts) sides() []string {
	var out []string
	for wagon, fact := range t.serving {
		if s, ok := fact.Get(); ok && s.Side == DerivedSide {
			out = append(out, wagon)
		}
	}
	slices.Sort(out)
	return out
}

func (t *TargetFacts) servingOf(wagon string) Fact[Serving] {
	placed := t.WagonPlacement(wagon)
	placement, ok := placed.Get()
	relation, related := t.shared.wagons[wagon].Relation.Get()
	inProcess := placement == definition.WagonInProcess
	switch {
	case !ok || !related || relation == Across && inProcess:
		return notKnown[Serving](placed.origin)
	case relation == Across:
		return known(Serving{Side: ProviderSide}, placed.origin)
	case inProcess:
		return known(Serving{Side: NoSide}, placed.origin)
	}
	peer := t.runtime == definition.RuntimeDockerCompose && placement == definition.WagonContainer
	return known(Serving{Side: DerivedSide, Peer: peer}, placed.origin)
}

// Composition returns how a resource is provided: as the target's override says,
// else the resource itself, else the target's default, else locally.
func (t *TargetFacts) Composition(resource string) Fact[definition.Composition] {
	r, ok := t.shared.resources[resource]
	o := t.overrides[resource]
	byDefault := at("targets", t.id, "default_composition")
	switch {
	case !ok:
		return Fact[definition.Composition]{}
	case o.composition != "" && o.object:
		return known(o.composition, Origin{at("targets", t.id, "composition", resource, "mode"), true})
	case o.composition != "":
		return known(o.composition, Origin{at("targets", t.id, "composition", resource), true})
	case r.composition != "":
		return known(r.composition, Origin{at("resources", resource, "composition"), true})
	case t.composition != "":
		return known(t.composition, Origin{byDefault, true})
	}
	return known(definition.CompositionLocal, Origin{Pointer: byDefault})
}

// Variant returns the engine of a resource: the one in the target's override, else
// the resource's own, else the first of its type. It is empty for a type that has
// none. For a queue and a bucket it is the local engine, also where the resource
// is managed.
func (t *TargetFacts) Variant(resource string) Fact[definition.Variant] {
	r, ok := t.shared.resources[resource]
	if !ok {
		return Fact[definition.Variant]{}
	}
	from := Origin{at("resources", resource, "variant"), r.variant != ""}
	variant := r.variant
	if o := t.overrides[resource]; o.variant != "" {
		variant, from = o.variant, Origin{at("targets", t.id, "composition", resource, "variant"), true}
		if t.withoutEffect(resource) {
			return notKnown[definition.Variant](from)
		}
	}
	if variant == "" {
		if all := variants[r.Type]; len(all) > 0 {
			variant = all[0]
		}
		return known(variant, from)
	}
	if !variantLegal(r.Type, variant) {
		return notKnown[definition.Variant](from)
	}
	return known(variant, from)
}

// withoutEffect says whether an engine in the target's override of a resource
// could not act: it would name a local engine for one that is managed there.
func (t *TargetFacts) withoutEffect(resource string) bool {
	composition, _ := t.Composition(resource).Get()
	return composition == definition.CompositionManaged && localEngineOnly[t.shared.resources[resource].Type]
}

// managed returns how many resources are managed on the target. It looks at the
// overrides alone, and not at every resource.
func (t *TargetFacts) managed() int {
	stated := t.shared.stated
	n := stated[definition.CompositionManaged]
	if t.composition == definition.CompositionManaged {
		n += stated[""]
	}
	for id, o := range t.overrides {
		own := t.shared.resources[id].composition
		if own == "" {
			own = t.composition
		}
		if o.composition == "" || o.composition == own {
			continue
		}
		switch definition.CompositionManaged {
		case o.composition:
			n++
		case own:
			n--
		}
	}
	return n
}
