package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/edit"
)

// Effect is something that a fix changes in the results of a definition, other than that
// it mends its finding. It says what changes, of which thing and on which target, relative
// to the finding that has the fix, as a lead does.
type Effect struct {
	What What
	// Kind and ID say which thing it is. The kind is empty for a unit, which is an entry
	// or what serves a wagon.
	Kind   Kind
	ID     LeadID
	Target LeadTarget
}

// What says what of a thing changes. There is one for each thing that a result holds,
// which says that the thing comes or goes, and one for each part that a thing has beside
// its identity. All that a unit has comes and goes with it and is not told apart.
type What uint8

const (
	// TheTarget is the target itself: its id or its kind.
	TheTarget What = iota + 1

	// TheUnit is a unit that comes or goes.
	TheUnit
	// NameOfUnit is the name of what serves a wagon. That of an entry is its id.
	NameOfUnit
	PlacementOfUnit
	CodeOfUnit
	SettingsOfUnit
	GrantsOfUnit

	// TheWagon is a wagon that comes or goes. What serves it is a unit.
	TheWagon
	ProviderOfWagon
	PlacementOfWagon
	// CallersOfWagon are those that are on the target.
	CallersOfWagon

	// TheResource is a resource that comes or goes, or is of another type.
	TheResource
	EngineOfResource
	CompositionOfResource
	PropertiesOfResource

	// TheSecret is a secret that comes or goes.
	TheSecret
	// SourceOfSecret is where it comes from, with its id there.
	SourceOfSecret
	ReadersOfSecret

	// TheDelivery is a queue that comes to call an entry, or no longer does. A delivery is
	// of the kind trigger and has the id of the entry.
	TheDelivery
	BatchOfDelivery
	// DelivererOfDelivery is who calls the entry.
	DelivererOfDelivery

	// NotShown is a loss that no result shows, of the part that the finding is about: a
	// version that is no longer asked for, for one.
	NotShown
)

// effectsOf has what each kind of fix changes, for those whose effects are always the same.
var effectsOf = struct {
	Environment, SecretLeft, MoreGranted, OneMessage []Effect
	Managed, AllManaged, OneEngine                   []Effect
	PropertyLeft, Engine, EngineOfAll, StateKept     []Effect
}{
	// A secret that is read from the environment, and no longer from the store.
	Environment: []Effect{{SourceOfSecret, OfSecret, SameID, AnyTarget}},
	// A secret that an entry no longer uses. What serves a wagon of the entry has its code.
	SecretLeft: []Effect{{ReadersOfSecret, OfSecret, NamedID, AnyTarget}, {SettingsOfUnit, "", CodeOfID, AnyTarget}},
	// A resource named alone gives more than one that is named with "read".
	MoreGranted: []Effect{{GrantsOfUnit, "", CodeOfID, ListedTarget}},
	OneMessage:  []Effect{{BatchOfDelivery, OfTrigger, SameID, AnyTarget}},
	// A resource that the target creates at the cloud provider. Its engine is then another.
	Managed:    []Effect{{CompositionOfResource, OfResource, SameID, SameTarget}, {EngineOfResource, OfResource, SameID, SameTarget}},
	AllManaged: []Effect{{CompositionOfResource, OfResource, EachID, SameTarget}, {EngineOfResource, OfResource, EachID, SameTarget}},
	OneEngine:  []Effect{{CompositionOfResource, OfResource, UsedID, SameTarget}, {EngineOfResource, OfResource, UsedID, SameTarget}},
	// No result shows what was not applied.
	PropertyLeft: []Effect{{NotShown, OfResource, SameID, AnyTarget}},
	Engine:       []Effect{{EngineOfResource, OfResource, SameID, SameTarget}},
	EngineOfAll:  []Effect{{EngineOfResource, OfResource, SameID, AnyTarget}},
	StateKept:    []Effect{{NotShown, OfTarget, SameID, SameTarget}},
}

// Staying says which callers a fix leaves a wagon.
type Staying uint8

const (
	// ProvidersCode leaves those that share the provider's code.
	ProvidersCode Staying = iota + 1
	// CallingFunctions leaves those in a language whose SDK can call a function.
	CallingFunctions
	// WithSDK leaves those in a language that has an SDK.
	WithSDK
)

// stays says whether a caller is one of those that are left. One whose language is not known
// stays, since nothing says that it could not.
func (c *check) stays(caller string, who Staying, home CodeSet) bool {
	e := c.facts.entries[caller]
	language, spoken := e.Language.Get()
	switch who {
	case ProvidersCode:
		return e.Code.value == home
	case CallingFunctions:
		return !spoken || sdks[language].callsFunction
	}
	return !spoken || hasSDK(language)
}

// leftKey tells which wagons are left the same callers.
type leftKey struct {
	outsideKey
	who Staying
}

// left are the callers that a fix leaves a wagon.
type left struct {
	callers any  // the list, as an edit writes it
	none    bool // it is empty
	outside bool // one of them has other code than the provider
	needs   bool // one of them needs the wagon's interface, or could
	lost    bool // one of the others is on a target
}

// fewerCallers is the fix that leaves a wagon only some of its callers. The list is read on
// every target.
func (c *check) fewerCallers(wagon string, who Staying) Fix {
	outside, callers := c.outsideKey(wagon)
	k := leftKey{outside, who}
	of, ok := c.left[k]
	if !ok {
		c.work.take(callers.Len())
		stay := []any{}
		for id := range callers.All() {
			if !c.stays(id, who, k.home) {
				of.lost = of.lost || c.support.onSomeTarget(id)
				continue
			}
			stay = append(stay, id)
			language, spoken := c.facts.entries[id].Language.Get()
			of.outside = of.outside || c.facts.entries[id].Code.value != k.home
			of.needs = of.needs || of.outside || !spoken || !hasSDK(language)
		}
		of.callers, of.none = edit.Freeze(stay), len(stay) == 0
		if c.left == nil {
			c.left = map[leftKey]left{}
		}
		c.left[k] = of
	}
	leads := leadsOf.CallersInside
	if who != ProvidersCode {
		leads = leadsOf.CallersSpeaking
	}
	fix := settingValue(at("seams", wagon, "callers"), of.callers, leads...)
	fix.Staying, fix.Nobody = who, of.none
	fix.Unread = c.d.Seams[wagon].Interface != nil && !of.needs
	fix.Reaches, fix.Effects = c.ofWagon(wagon), c.effectsOfFewer(wagon, of)
	return fix
}

// The effects of leaving a wagon fewer callers. Placed apart, one that was called from outside
// was served by the provider's own entry, and then a unit of its own serves it. That unit has
// the code of the provider, and so reads the secrets that the provider does. Who calls the
// wagon finds it at another address, or not at all.
var (
	callersGone   = Effect{CallersOfWagon, OfWagon, SameID, AnyTarget}
	callersReach  = Effect{SettingsOfUnit, "", CallingID, AnyTarget}
	sideComes     = Effect{TheUnit, OfWagon, SameID, AnyTarget}
	sideReads     = Effect{ReadersOfSecret, OfSecret, ReadID, AnyTarget}
	callersFewer  = []Effect{callersGone, callersReach}
	sidesReach    = []Effect{callersReach} // only what serves another wagon ran the code of a caller
	callersInside = []Effect{callersGone, callersReach, sideComes, sideReads}
	nobodyLost    = []Effect{callersReach, sideComes, sideReads}
)

func (c *check) effectsOfFewer(wagon string, of left) List[Effect] {
	w := c.facts.wagons[wagon]
	relation, _ := w.Relation.Get()
	if relation != Across || of.outside {
		if !of.lost {
			return listOf(sidesReach...)
		}
		return listOf(callersFewer...)
	}
	effects := callersInside
	if !of.lost {
		effects = nobodyLost
	}
	if !c.usesSecrets(w.Provider.value) {
		effects = effects[:len(effects)-1]
	}
	return listOf(effects...)
}

func (c *check) usesSecrets(entry string) bool { return len(c.facts.entries[entry].ties.secrets) > 0 }

// effectsOfEntry are those of running an entry as a container that someone else ran. The
// target then calls it for its queues.
func (c *check) effectsOfEntry(entry string) List[Effect] {
	effects := []Effect{{PlacementOfUnit, OfEntry, SameID, SameTarget}, {DelivererOfDelivery, OfTrigger, SameID, SameTarget}}
	if len(c.facts.entries[entry].ties.messages) == 0 {
		effects = effects[:1]
	}
	return listOf(effects...)
}

// called says whether a unit of a target calls a wagon, other than what serves the wagon.
func (c *check) called(t *TargetFacts, wagon string) bool {
	callers, ok := c.facts.wagons[wagon].Callers.Get()
	if !ok || !c.work.take(callers.Len()) {
		return false
	}
	for id := range callers.All() {
		if t.Holds(id) || slices.ContainsFunc(c.support.sidesOf(t, id), func(side string) bool { return side != wagon }) {
			return true
		}
	}
	return false
}

// effectsOfContainer are those of serving a wagon from a container. Who calls a wagon that
// was a function then reaches it in another way.
func (c *check) effectsOfContainer(t *TargetFacts, in instance) List[Effect] {
	effects := []Effect{{PlacementOfWagon, OfWagon, SameID, SameTarget}, {PlacementOfUnit, OfWagon, SameID, SameTarget}}
	if in.wagon == definition.WagonFunction {
		effects = append(effects, Effect{SettingsOfUnit, "", CallingID, SameTarget})
	}
	return listOf(effects...)
}

// effectsOfInside are those of running a wagon in its callers. What served it is no more.
func (c *check) effectsOfInside(t *TargetFacts, in instance) List[Effect] {
	effects := []Effect{{PlacementOfWagon, OfWagon, SameID, SameTarget}, {TheUnit, OfWagon, SameID, SameTarget}}
	if c.called(t, in.about.ID) {
		effects = append(effects, Effect{SettingsOfUnit, "", CallingID, SameTarget})
	}
	if c.usesSecrets(c.facts.wagons[in.about.ID].Provider.value) {
		effects = append(effects, Effect{ReadersOfSecret, OfSecret, ReadID, SameTarget})
	}
	return listOf(effects...)
}

// effectsOfEntries are those of having entries on a target that had none. They are the same for
// each such target.
func (c *check) effectsOfEntries() List[Effect] {
	if c.filled.Len() > 0 {
		return c.filled
	}
	calls, reads, messages := false, false, false
	if c.work.take(len(c.facts.wagonIDs) + len(c.facts.entryIDs)) {
		for _, w := range c.facts.wagons {
			calls = calls || w.Callers.value.Len() > 0
		}
		for _, e := range c.facts.entries {
			reads, messages = reads || len(e.ties.secrets) > 0, messages || len(e.ties.messages) > 0
		}
	}
	effects := []Effect{{TheUnit, OfEntry, EachID, SameTarget}}
	if calls {
		effects = append(effects, Effect{CallersOfWagon, OfWagon, EachID, SameTarget})
	}
	if reads {
		effects = append(effects, Effect{ReadersOfSecret, OfSecret, EachID, SameTarget})
	}
	if messages {
		effects = append(effects, Effect{TheDelivery, OfTrigger, EachID, SameTarget})
	}
	c.filled = listOf(effects...)
	return c.filled
}
