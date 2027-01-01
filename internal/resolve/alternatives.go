package resolve

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/edit"
)

// The ways out of each refusal, as edits. A way that the table of refusals would refuse as well
// is not offered, and nor is one that is known to break a rule. What is told of them is in
// refusals.go.

// ways are the ways out of a refusal. With no fix there is none.
type ways struct {
	fixes []Fix
	// inside says why the wagon cannot run in the process of its callers, where it cannot.
	inside obstacle
	// splits says that a change was left out, since another process would have two engines after
	// it, and unpassed that one was since no credentials would then be passed.
	splits, unpassed bool
}

// obstacle is what keeps a wagon from running in the process of its callers.
type obstacle uint8

const (
	noObstacle obstacle = iota
	outsideCode
	unknownCode // it is not known whether each caller has the provider's code
)

// waysOut has the ways out of each refusal that has any.
var waysOut = map[refusal]func(*check, *TargetFacts, instance) ways{
	externalEntry:      containEntry,
	externalWagon:      runWagon,
	secretOfStore:      readEnvironment,
	secretNotDelivered: leaveSecret,
	accessLevel:        nameAlone,
	queueBatch:         oneMessage,
	pythonApart:        runInside,
	providerApart:      runInside,
	functionProvider:   runInside,
	providerWithoutSDK: runInside,
	outsideCaller:      callersLeft(ProvidersCode),
	unreadInterface:    leaveInterface,
	functionCaller:     callFunction,
	callerWithoutSDK:   callersLeft(WithSDK),
	localEngine:        manage,
	noEntry:            someEntry,
	severalEngines:     oneEngine,
	resourceProperty:   leaveProperty,
	localState:         stateBackend,
}

func setEdit(pointer string, v any) edit.Edit {
	return edit.Edit{Action: edit.Set, Pointer: pointer, Value: edit.Freeze(v)}
}

func removeEdit(pointer string) edit.Edit { return edit.Edit{Action: edit.Remove, Pointer: pointer} }

// nearest is a fix that changes what its effects say.
func nearest(effects List[Effect], leads []Lead, edits ...edit.Edit) Fix {
	return Fix{Class: Nearest, Edits: edits, Effects: effects, Leads: listOf(leads...)}
}

// equally is a fix that leaves every result as it was.
func equally(edits ...edit.Edit) Fix { return Fix{Class: Equal, Edits: edits} }

// containEntry has Caravan run an entry that someone else runs.
func containEntry(c *check, _ *TargetFacts, in instance) ways {
	return ways{fixes: []Fix{nearest(c.effectsOfEntry(in.about.ID), leadsOf.EntryContained, setEdit(in.at.pointer, string(definition.EntryContainer)))}}
}

// runWagon has Caravan run a wagon that someone else runs.
func runWagon(c *check, t *TargetFacts, in instance) ways {
	w := runInside(c, t, in)
	if fix, ok := c.contained(t, in); ok {
		w.fixes = append([]Fix{fix}, w.fixes...)
	}
	return w
}

// contained places a wagon in a container, where the target supports that.
func (c *check) contained(t *TargetFacts, in instance) (Fix, bool) {
	wagon := in.about.ID
	_, spoken := c.support.languageOfProvider(wagon)
	if _, related := c.facts.wagons[wagon].Relation.Get(); !spoken || !related || c.support.refusesWagon(t, wagon, definition.WagonContainer) {
		return Fix{}, false
	}
	fix := nearest(c.effectsOfContainer(t, in), leadsOf.WagonContained, c.placing(t, in, definition.WagonContainer)...)
	fix.Reaches = c.ofWagon(wagon)
	return fix, true
}

// runInside runs a wagon in the process of its callers, where each of them has its
// provider's code.
func runInside(c *check, t *TargetFacts, in instance) ways {
	switch why := c.obstacleOf(in.about.ID); why {
	case noObstacle:
		fix := nearest(c.effectsOfInside(t, in), leadsOf.WagonInside, c.placing(t, in, definition.WagonInProcess)...)
		fix.Reaches = c.ofWagon(in.about.ID)
		return ways{fixes: []Fix{fix}}
	default:
		return ways{inside: why}
	}
}

// obstacleOf says what keeps a wagon from running in the process of its callers.
func (c *check) obstacleOf(wagon string) obstacle {
	switch relation, ok := c.facts.wagons[wagon].Relation.Get(); {
	case !ok:
		return unknownCode
	case relation == Across:
		return outsideCode
	}
	return noObstacle
}

// placing places a wagon in another way. Where it is then a function nowhere, the stage of
// its function goes.
func (c *check) placing(t *TargetFacts, in instance, to definition.WagonPlacement) []edit.Edit {
	edits := []edit.Edit{setEdit(in.at.pointer, string(to))}
	if c.d.Seams[in.about.ID].FunctionStage != nil && c.support.lastFunction(t, in.about.ID) {
		edits = append(edits, removeEdit(at("seams", in.about.ID, "function_stage")))
	}
	return edits
}

// readEnvironment reads a secret from the environment.
func readEnvironment(c *check, _ *TargetFacts, in instance) ways {
	edits := []edit.Edit{setEdit(in.at.pointer, string(definition.SecretFromEnv))}
	if c.d.Secrets[in.about.ID].ID != nil {
		edits = append(edits, removeEdit(at("secrets", in.about.ID, "id")))
	}
	return ways{fixes: []Fix{nearest(listOf(effectsOf.Environment...), nil, edits...)}}
}

// leaveSecret takes a secret out of "uses".
func leaveSecret(c *check, _ *TargetFacts, in instance) ways {
	if c.support.wantedBy(in.about.ID, in.id).items > 1 { // another one names it
		return ways{fixes: []Fix{leftOut(equally(removeEdit(in.at.pointer)))}}
	}
	return ways{fixes: []Fix{nearest(listOf(effectsOf.SecretLeft...), leadsOf.LeftOut, removeEdit(in.at.pointer))}}
}

// leftOut gives a fix that takes an item out of "uses" its leads.
func leftOut(f Fix) Fix {
	if f.Edits[0].Action == edit.Remove {
		f.Leads = listOf(leadsOf.LeftOut...)
	}
	return f
}

// nameAlone names a resource alone, with no access, or takes the item out where another one
// or a trigger gives what it asks for. There is no way where the entry would lose something.
func nameAlone(c *check, _ *TargetFacts, in instance) ways {
	entry, kind := in.about.ID, c.facts.resources[in.id].Type
	place := strings.TrimSuffix(in.at.pointer, "/access")
	by := c.support.wantedBy(entry, in.id)
	named := by.alone > 0
	var others []definition.Access // what it may do by the rest
	if named {
		others = append(others, accessAlone[kind])
	}
	for access, items := range by.by {
		if access == in.access {
			items--
		}
		if items > 0 && slices.Contains(accesses[kind], access) {
			others = append(others, access)
		}
	}
	if by.receives {
		others = append(others, definition.AccessConsumer)
	}
	alone := setEdit(place, in.id)
	if named {
		alone = removeEdit(place)
	}
	if !slices.Contains(accesses[kind], in.access) {
		return ways{fixes: []Fix{leftOut(Fix{Edits: []edit.Edit{alone}})}}
	}
	if in.access == definition.AccessConsumer {
		if !slices.Contains(others, in.access) {
			return ways{}
		}
		return ways{fixes: []Fix{leftOut(equally(removeEdit(place)))}}
	}
	before, after := append(slices.Clone(others), in.access), others
	if !named {
		after = append(slices.Clone(others), accessAlone[kind])
	}
	if slices.Equal(unionOf(before), unionOf(after)) {
		return ways{fixes: []Fix{leftOut(equally(alone))}}
	}
	gains := c.grantedOn(entry, in.id)
	if gains.Len() == 0 {
		return ways{fixes: []Fix{leftOut(equally(alone))}}
	}
	fix := nearest(listOf(effectsOf.MoreGranted...), nil, alone)
	fix.On = gains
	return ways{fixes: []Fix{leftOut(fix)}}
}

// grantedOn returns the targets of the definition on which a unit with an entry's code is
// granted something of a resource. It is worked out once, since an item of "uses" is the same
// on every target.
func (c *check) grantedOn(entry, resource string) List[string] {
	return c.targetsWith(entry, resource, func(t *TargetFacts) bool {
		composition, _ := t.Composition(resource).Get()
		m, _ := t.modeOf(composition)
		return m == modeProvisioned
	})
}

// deliveredOn returns the targets of the definition on which a unit with an entry's code gets
// the secrets that the entry uses.
func (c *check) deliveredOn(entry string) List[string] {
	return c.targetsWith(entry, "", func(t *TargetFacts) bool { return t.runtime == definition.RuntimeAWS })
}

// targetsWith returns the targets that have a unit with an entry's code and for which
// something holds. What it is about, other than the entry, is given to keep the answer by.
func (c *check) targetsWith(entry, about string, holds func(*TargetFacts) bool) List[string] {
	k := [2]string{entry, about}
	if on, ok := c.having[k]; ok {
		return on
	}
	var on []string
	for _, id := range c.facts.targetIDs {
		if !c.work.take(1) {
			break
		}
		t := c.support.target(id)
		if t == nil {
			break
		}
		if holds(t) && c.support.runs(t, entry) {
			on = append(on, id)
		}
	}
	if c.having == nil {
		c.having = map[[2]string]List[string]{}
	}
	c.having[k] = listOf(on...)
	return c.having[k]
}

// oneMessage takes messages one at a time.
func oneMessage(_ *check, _ *TargetFacts, in instance) ways {
	return ways{fixes: []Fix{nearest(listOf(effectsOf.OneMessage...), nil, removeEdit(in.at.pointer))}}
}

// leaveInterface takes out an interface that nothing reads.
func leaveInterface(_ *check, _ *TargetFacts, in instance) ways {
	return ways{fixes: []Fix{equally(removeEdit(in.at.pointer))}}
}

// callersLeft leaves a wagon only some of its callers.
func callersLeft(who Staying) func(*check, *TargetFacts, instance) ways {
	return func(c *check, _ *TargetFacts, in instance) ways {
		fix := c.fewerCallers(in.about.ID, who)
		fix.Class = Nearest
		return ways{fixes: []Fix{fix}}
	}
}

// callFunction runs a wagon in a container, or leaves it only the callers that can call a
// function.
func callFunction(c *check, t *TargetFacts, in instance) ways {
	w := callersLeft(CallingFunctions)(c, t, in)
	if fix, ok := c.contained(t, in); ok {
		w.fixes = append([]Fix{fix}, w.fixes...)
	}
	return w
}

// manage has a target create a resource at the cloud provider. It is written for the target,
// so that no other one changes: where the target states how the resource is provided, and
// else in its default, if that did decide it.
func manage(c *check, t *TargetFacts, in instance) ways {
	byDefault := at("targets", t.id, "default_composition")
	// Once the default is to manage it, a local engine that the target gives one cannot act.
	if in.from.Pointer == byDefault && !c.composed(t).engines {
		return ways{fixes: []Fix{nearest(listOf(effectsOf.AllManaged...), leadsOf.Managed, setEdit(byDefault, string(definition.CompositionManaged)))}}
	}
	return ways{fixes: []Fix{nearest(listOf(effectsOf.Managed...), leadsOf.Managed, c.composing(t, in.id, definition.CompositionManaged, "", true)...)}}
}

// composing writes how a target provides a resource, and its engine unless that is empty. What
// the target already states of it stays, other than an engine that cannot act any more. The
// first of several resources makes the map, where there is none.
func (c *check) composing(t *TargetFacts, resource string, how definition.Composition, engine definition.Variant, first bool) []edit.Edit {
	stated := c.d.Targets[t.id].Composition
	place := at("targets", t.id, "composition", resource)
	o, there := t.overrides[resource]
	if there && o.object {
		var edits []edit.Edit
		if how != "" {
			edits = append(edits, setEdit(place+"/mode", string(how)))
		}
		switch {
		case engine != "" && engine != o.variant:
			edits = append(edits, setEdit(place+"/variant", string(engine)))
		case o.variant != "" && how == definition.CompositionManaged && localEngineOnly[c.facts.resources[resource].Type]:
			edits = append(edits, removeEdit(place+"/variant"))
		}
		return edits
	}
	var edits []edit.Edit
	if stated == nil && first {
		edits = append(edits, setEdit(at("targets", t.id, "composition"), map[string]any{}))
	}
	if how == "" {
		how = o.composition
	}
	if engine == "" {
		return append(edits, setEdit(place, string(how)))
	}
	detail := map[string]any{"variant": string(engine)}
	if how != "" {
		detail["mode"] = string(how)
	}
	return append(edits, setEdit(place, detail))
}

// someEntry gives a target every entry, or those that the author lists.
func someEntry(c *check, t *TargetFacts, in instance) ways {
	everything := Reach{Entries: listOf(c.facts.entryIDs...), Wagons: listOf(c.facts.wagonIDs...)}
	all := nearest(c.effectsOfEntries(), leadsOf.Entries, removeEdit(in.at.pointer))
	some := nearest(all.Effects, leadsOf.Entries, edit.Edit{Action: edit.Set, Pointer: in.at.pointer, Choose: true})
	some.Choices = listOf(Choice{Told: "list the entries that this target runs", Kind: OfEntry, IDs: everything.Entries})
	return ways{fixes: reaching(everything, []Fix{all, some})}
}

// leaveProperty takes out a key that no target applies, or writes the engine that there is
// where another one was decided.
func leaveProperty(c *check, t *TargetFacts, in instance) ways {
	if in.about.Part != "variant" {
		return ways{fixes: []Fix{nearest(listOf(effectsOf.PropertyLeft...), nil, removeEdit(in.at.pointer))}}
	}
	kind := c.facts.resources[in.id].Type
	effects, leads := effectsOf.EngineOfAll, leadsOf.Variant
	if in.from.Pointer != at("resources", in.id, "variant") {
		effects, leads = effectsOf.Engine, leadsOf.OverrideVariant
	}
	var fixes []Fix
	for _, engine := range offered(kind) {
		fixes = append(fixes, nearest(listOf(effects...), leads, setEdit(in.at.pointer, string(engine))))
	}
	return ways{fixes: reaching(c.ofEngines(kind), fixes)}
}

// offered returns the engines of a type that a target can have.
func offered(t definition.ResourceType) []definition.Variant {
	return slices.DeleteFunc(slices.Clone(variants[t]), func(v definition.Variant) bool { return !runsEngine(t, v) })
}

// stateBackend keeps the state of a target in a bucket, which the author names.
func stateBackend(_ *check, t *TargetFacts, _ instance) ways {
	place := at("targets", t.id, "backend")
	fix := nearest(listOf(effectsOf.StateKept...), nil, setEdit(place, map[string]any{}),
		edit.Edit{Action: edit.Set, Pointer: place + "/bucket", Choose: true}, edit.Edit{Action: edit.Set, Pointer: place + "/lock_table", Choose: true})
	fix.Choices = backendChoices
	return ways{fixes: []Fix{fix}}
}

var backendChoices = listOf(
	Choice{Edit: 1, What: `a "bucket"`, Examples: listOf("shop-state")},
	Choice{Edit: 2, What: `a "lock_table"`, Examples: listOf("shop-locks")})
