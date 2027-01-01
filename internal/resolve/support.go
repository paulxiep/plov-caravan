package resolve

import (
	"cmp"
	"maps"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// What a definition can say and Caravan does not do. It is one table, and nothing else decides
// it: the rules ask here before they offer something, and so does each way out of a refusal.
// What is told of a refusal is in refusals.go.

// refusal is one row of the table.
type refusal uint8

const (
	externalEntry refusal = iota + 1
	externalWagon
	secretOfStore
	secretNotDelivered
	accessLevel
	httpTrigger
	singletonEntry
	volumeResource
	cronTrigger
	kvResource
	queueBatch
	pythonApart
	providerApart
	functionProvider
	outsideCaller
	unreadInterface
	providerWithoutSDK
	functionCaller
	callerWithoutSDK
	localEngine
	noEntry
	severalEngines
	resourceProperty
	localState
)

// row says when something is refused. Exactly one of cases and wagon is there.
type row struct {
	refusal refusal
	code    diag.Code
	// on is the kind of target that refuses it. When empty, each does.
	on definition.Runtime
	// cases gives what a target has of it.
	cases func(*support, *TargetFacts) []instance
	// wagon says whether it is so for a wagon that the target places in a way, which need not
	// be the way that it does. It is asked for the placements in places alone.
	wagon  func(*support, *TargetFacts, string, definition.WagonPlacement) (instance, bool)
	places []definition.WagonPlacement
}

// instance is one thing that is refused, with the facts that decided it.
type instance struct {
	about Subject
	at    part
	// id is the resource or the secret that it is about, where the subject is another thing.
	id string
	// index is the place of the item of "uses", or of the trigger, in its list.
	index  int
	access definition.Access
	// units are those on the target that have the entry's code: the entry, and what serves the
	// wagons that it provides.
	units []Subject
	// wagon is where the wagon is placed.
	wagon definition.WagonPlacement
	// callers are the callers that it is about.
	callers []string
	// from is where it was decided.
	from Origin
}

var (
	placedApart = []definition.WagonPlacement{definition.WagonContainer, definition.WagonFunction, definition.WagonExternal}
	inOwnUnit   = []definition.WagonPlacement{definition.WagonContainer, definition.WagonFunction}
	asFunction  = []definition.WagonPlacement{definition.WagonFunction}
	container   = []definition.WagonPlacement{definition.WagonContainer}
	external    = []definition.WagonPlacement{definition.WagonExternal}
)

var rows = []row{
	{refusal: externalEntry, code: diag.TargetExternal, cases: externalEntries},
	{refusal: externalWagon, code: diag.TargetExternal, places: external, wagon: whereverPlaced},
	{refusal: secretOfStore, code: diag.TargetSecretStore, cases: secretsOfStore},
	{refusal: secretNotDelivered, code: diag.TargetSecretNotDelivered, on: definition.RuntimeDockerCompose, cases: secretsUsed},
	{refusal: accessLevel, code: diag.TargetAccessLevel, cases: accessesUsed},
	{refusal: httpTrigger, code: diag.TargetHTTPTrigger, on: definition.RuntimeAWS, cases: httpTriggersOf},
	{refusal: singletonEntry, code: diag.TargetSingleton, on: definition.RuntimeAWS, cases: singletons},
	{refusal: volumeResource, code: diag.TargetVolume, cases: ofType(definition.ResourceVolume)},
	{refusal: cronTrigger, code: diag.TargetCron, cases: cronTriggersOf},
	{refusal: kvResource, code: diag.TargetKV, cases: ofType(definition.ResourceKV)},
	{refusal: queueBatch, code: diag.TargetQueueBatch, cases: batches},
	{refusal: pythonApart, code: diag.TargetPythonProviderApart, places: inOwnUnit, wagon: providerNotApart(true)},
	{refusal: providerApart, code: diag.TargetProviderApart, places: container, wagon: providerNotApart(false)},
	{refusal: functionProvider, code: diag.TargetFunctionProvider, on: definition.RuntimeAWS, places: asFunction, wagon: providerNoFunction},
	{refusal: outsideCaller, code: diag.TargetAcrossCodeSets, places: placedApart, wagon: calledFromOutside},
	{refusal: unreadInterface, code: diag.TargetAcrossCodeSets, places: placedApart, wagon: interfaceStated},
	{refusal: providerWithoutSDK, code: diag.TargetProviderNoSDK, places: inOwnUnit, wagon: providerNoSDK},
	{refusal: functionCaller, code: diag.TargetFunctionCaller, on: definition.RuntimeAWS, places: asFunction, wagon: callersOfFunction},
	{refusal: callerWithoutSDK, code: diag.TargetCallerNoSDK, places: placedApart, wagon: callersNoSDK},
	{refusal: localEngine, code: diag.TargetLocalEngine, on: definition.RuntimeAWS, cases: localResources},
	{refusal: noEntry, code: diag.TargetNoEntry, on: definition.RuntimeAWS, cases: withoutEntry},
	{refusal: severalEngines, code: diag.TargetSelectorConflict, on: definition.RuntimeDockerCompose, cases: unitsOfSeveralEngines},
	{refusal: resourceProperty, code: diag.TargetResourceProperty, cases: properties},
	{refusal: localState, code: diag.TargetStateBackend, cases: withoutBackend},
}

// support asks the table about the targets of one call. It reads the facts, what the
// definition states, and what is lacking for a target. What it works out is kept, so that it
// is worked out once.
type support struct {
	d     *definition.Definition
	facts *Facts
	lacks map[string][]lack
	work  *work

	targets   map[string]*TargetFacts        // those that are not selected, once asked for
	sides     map[string]map[string][]string // by target, and then by the provider
	entries   []string                       // those that ask for something that is refused somewhere
	looked    bool                           // says that those are known
	unsuited  map[string]unsuited            // by wagon, "" for all that every entry calls
	receivers map[string]unsuited            // by target, those of "" that are on it
	somewhere map[string]bool                // the entries that a target of the definition has
	functions map[string]int                 // how many targets place a wagon as a function
	wants     map[string]map[string]wanted   // by entry, and then by what it asks for
}

// unsuited are callers of a wagon that cannot do what every other one can.
type unsuited struct {
	function []string       // their SDK cannot call a function
	sdk      []string       // their language has no SDK
	places   map[string]int // where each of both is among the callers
}

// add puts a caller where its language says, if it is unsuited.
func (u *unsuited) add(id string, language Fact[string]) bool {
	switch spoken, ok := language.Get(); {
	case !ok:
		return false
	case !hasSDK(spoken):
		u.sdk = append(u.sdk, id)
	case !sdks[spoken].callsFunction:
		u.function = append(u.function, id)
	default:
		return false
	}
	return true
}

// wanted is what an entry asks for of one resource or secret, by all items of its "uses" and
// its triggers together.
type wanted struct {
	items    int // how many items name it
	alone    int // how many of them have no access
	by       map[definition.Access]int
	receives bool // a trigger takes its messages
}

// wantedBy returns what an entry asks for of a resource or a secret. The items of an entry are
// looked at once, however many of them name one thing.
func (s *support) wantedBy(entry, id string) wanted {
	of, ok := s.wants[entry]
	if !ok {
		of = map[string]wanted{}
		uses, messages := s.d.Entries[entry].Uses, s.facts.entries[entry].ties.messages
		if s.work.take(len(uses) + len(messages)) {
			for _, u := range uses {
				h := of[usedID(u)]
				h.items++
				if u.Grant == nil {
					h.alone++
				} else {
					if h.by == nil {
						h.by = map[definition.Access]int{}
					}
					h.by[u.Grant.Access]++
				}
				of[usedID(u)] = h
			}
			for _, m := range messages {
				h := of[m.queue]
				h.receives = true
				of[m.queue] = h
			}
		}
		if s.wants == nil {
			s.wants = map[string]map[string]wanted{}
		}
		s.wants[entry] = of
	}
	return of[id]
}

// cases gives all that a row refuses on a target.
func (s *support) cases(r row, t *TargetFacts) []instance {
	if r.on != "" && r.on != t.runtime || !s.work.take(1) {
		return nil
	}
	if r.cases != nil {
		return r.cases(s, t)
	}
	if !s.work.take(len(t.wagons)) {
		return nil
	}
	var out []instance
	for id := range t.wagons {
		if placement, ok := t.WagonPlacement(id).Get(); ok {
			if one, refused := s.wagon(r, t, id, placement); refused {
				out = append(out, one)
			}
		}
	}
	return out
}

// wagon says whether a row refuses a placement of a wagon on a target.
func (s *support) wagon(r row, t *TargetFacts, id string, placement definition.WagonPlacement) (instance, bool) {
	if r.wagon == nil || r.on != "" && r.on != t.runtime || !slices.Contains(r.places, placement) {
		return instance{}, false
	}
	one, refused := r.wagon(s, t, id, placement)
	if !refused {
		return instance{}, false
	}
	one.wagon, one.from = placement, t.WagonPlacement(id).Origin()
	if one.at.pointer == "" {
		one.about, one.at = Subject{OfWagon, id, "placement"}, value(one.from.Pointer)
	}
	return one, true
}

// refusesWagon says whether a target refuses a wagon because of where it is placed, if it
// were placed there. What the wagon states beside its placement is not counted: it has a
// finding of its own.
func (s *support) refusesWagon(t *TargetFacts, id string, placement definition.WagonPlacement) bool {
	return slices.ContainsFunc(rows, func(r row) bool {
		_, refused := s.wagon(r, t, id, placement)
		return refused && r.refusal != unreadInterface
	})
}

// runsEntry says whether an entry can be placed in a way.
func runsEntry(placement definition.EntryPlacement) bool {
	return placement != definition.EntryExternal
}

// takesFrom says whether a secret can come from a source.
func takesFrom(source definition.SecretSource) bool { return source != definition.SecretFromStore }

// runsEngine says whether a target can have a variant of a type: one that a mode of the type
// has for its engine, or one that says nothing where the type has an engine of its own.
func runsEngine(t definition.ResourceType, v definition.Variant) bool {
	return slices.Contains(modes[t][modeLocal].engines, v)
}

// target returns the facts of any target of the definition, and nil when the work has run
// out. No rule is applied to one that is not selected.
func (s *support) target(id string) *TargetFacts {
	if t, ok := s.facts.targets[id]; ok {
		return t
	}
	if t, ok := s.targets[id]; ok {
		return t
	}
	t := s.facts.targetFacts(s.d, id, s.work)
	if t != nil {
		if s.targets == nil {
			s.targets = map[string]*TargetFacts{}
		}
		s.targets[id] = t
	}
	return t
}

// sidesOf returns the wagons whose serving side on a target has the code of an entry, sorted.
func (s *support) sidesOf(t *TargetFacts, entry string) []string {
	of, ok := s.sides[t.id]
	if !ok {
		of = map[string][]string{}
		if s.work.take(len(t.serving)) {
			for _, wagon := range t.sides() {
				if provider, ok := s.facts.wagons[wagon].Provider.Get(); ok {
					of[provider] = append(of[provider], wagon)
				}
			}
		}
		if s.sides == nil {
			s.sides = map[string]map[string][]string{}
		}
		s.sides[t.id] = of
	}
	return of[entry]
}

// unitsOf returns the units of a target that have the code of an entry.
func (s *support) unitsOf(t *TargetFacts, entry string) []Subject {
	var out []Subject
	if t.Holds(entry) {
		out = append(out, Subject{Kind: OfEntry, ID: entry})
	}
	for _, wagon := range s.sidesOf(t, entry) {
		out = append(out, Subject{Kind: OfWagon, ID: wagon})
	}
	return out
}

// runs says whether a target has a unit with the code of an entry. Such a unit gets the
// address of each wagon that the entry calls.
func (s *support) runs(t *TargetFacts, entry string) bool {
	return t.Holds(entry) || len(s.sidesOf(t, entry)) > 0
}

// running returns the entries whose code a unit of a target has, each once. The list can be one
// that others read too.
func (s *support) running(t *TargetFacts) []string {
	out := slices.Clip(t.entryIDs)
	s.sidesOf(t, "")
	for _, entry := range sortedKeys(s.sides[t.id]) {
		if !t.Holds(entry) {
			out = append(out, entry)
		}
	}
	s.work.take(len(out))
	return out
}

// asking returns the entries to look at for what a target refuses of them: those whose code it
// runs. Where it lists its entries those are few, and the others of the definition are not looked
// at. Where it does not it runs every entry, and only those are looked at that have an item of
// "uses" or a trigger, or are a singleton.
func (s *support) asking(t *TargetFacts) []string {
	if t.entriesStated {
		return s.running(t)
	}
	if !s.looked && s.work.take(len(s.facts.entryIDs)) {
		s.looked = true
		for _, id := range s.facts.entryIDs {
			if e := s.d.Entries[id]; len(e.Uses)+len(e.Triggers) > 0 || e.Singleton != nil {
				s.entries = append(s.entries, id)
			}
		}
	}
	return s.entries
}

// externalEntries: an entry that someone else runs.
func externalEntries(s *support, t *TargetFacts) []instance {
	if !t.entriesStated || !s.work.take(len(t.entryIDs)) {
		return nil
	}
	var out []instance
	for _, id := range t.entryIDs {
		fact := t.EntryPlacement(id)
		if placement, ok := fact.Get(); ok && !runsEntry(placement) {
			out = append(out, instance{about: Subject{OfEntry, id, "placement"}, at: value(fact.Origin().Pointer), from: fact.Origin()})
		}
	}
	return out
}

// whereverPlaced is for a placement that is refused for every wagon.
func whereverPlaced(*support, *TargetFacts, string, definition.WagonPlacement) (instance, bool) {
	return instance{}, true
}

// secretsOfStore: a secret that comes from a store, also one that nothing uses.
func secretsOfStore(s *support, _ *TargetFacts) []instance {
	if !s.work.take(len(s.facts.secretIDs)) {
		return nil
	}
	var out []instance
	for _, id := range s.facts.secretIDs {
		if !takesFrom(s.facts.secrets[id].from) {
			out = append(out, instance{about: Subject{OfSecret, id, "from"}, at: value(at("secrets", id, "from"))})
		}
	}
	return out
}

// used calls a function with each item of "uses" that a unit of a target gets. An item is
// looked at once, whatever number of units have it.
func (s *support) used(t *TargetFacts, each func(entry string, i int, u definition.Use, units []Subject)) {
	for _, id := range s.asking(t) {
		uses := s.d.Entries[id].Uses
		if !s.work.take(1 + len(uses)) {
			return
		}
		units := s.unitsOf(t, id)
		if len(units) == 0 {
			continue
		}
		for i, u := range uses {
			each(id, i, u, units)
		}
	}
}

// secretsUsed: a secret that a unit uses.
func secretsUsed(s *support, t *TargetFacts) []instance {
	var out []instance
	s.used(t, func(entry string, i int, u definition.Use, units []Subject) {
		id := usedID(u)
		_, isSecret := s.facts.secrets[id]
		if _, isResource := s.facts.resources[id]; !isSecret || isResource {
			return
		}
		out = append(out, instance{about: Subject{OfEntry, entry, "uses " + id}, at: value(item(at("entries", entry, "uses"), i)), id: id, index: i, units: units})
	})
	return out
}

// accessesUsed: a resource that a unit uses with an access, also with one that its type does
// not have.
func accessesUsed(s *support, t *TargetFacts) []instance {
	var out []instance
	s.used(t, func(entry string, i int, u definition.Use, units []Subject) {
		if u.Grant == nil {
			return
		}
		id := u.Grant.Resource
		if _, ok := s.facts.resources[id]; !ok {
			return
		}
		out = append(out, instance{
			about: Subject{OfEntry, entry, "uses " + id + " " + string(u.Grant.Access)}, at: value(item(at("entries", entry, "uses"), i) + "/access"),
			id: id, index: i, access: u.Grant.Access, units: units,
		})
	})
	return out
}

// triggers calls a function with each trigger of the entries that are on a target. What
// serves a wagon has the code of an entry, and not its triggers.
func (s *support) triggers(t *TargetFacts, each func(entry string, i int, trigger definition.Trigger, pointer string)) {
	for _, id := range s.asking(t) {
		triggers := s.d.Entries[id].Triggers
		if !s.work.take(1) {
			return
		}
		if !t.Holds(id) {
			continue
		}
		if !s.work.take(len(triggers)) {
			return
		}
		for i, trigger := range triggers {
			each(id, i, trigger, item(at("entries", id, "triggers"), i))
		}
	}
}

func httpTriggersOf(s *support, t *TargetFacts) []instance {
	var out []instance
	s.triggers(t, func(entry string, i int, trigger definition.Trigger, pointer string) {
		if trigger.HTTP != nil {
			out = append(out, instance{about: Subject{OfTrigger, entry, "http"}, at: value(pointer + "/http"), index: i})
		}
	})
	return out
}

func cronTriggersOf(s *support, t *TargetFacts) []instance {
	var out []instance
	s.triggers(t, func(entry string, i int, trigger definition.Trigger, pointer string) {
		if trigger.Cron != nil {
			out = append(out, instance{about: Subject{OfTrigger, entry, "cron " + trigger.Cron.Path}, at: value(pointer + "/cron"), index: i})
		}
	})
	return out
}

// batches: a trigger that takes another number of messages than one at a time.
func batches(s *support, t *TargetFacts) []instance {
	var out []instance
	s.triggers(t, func(entry string, i int, trigger definition.Trigger, pointer string) {
		if trigger.Queue != nil && batchOf(*trigger.Queue) != 1 {
			out = append(out, instance{about: Subject{OfTrigger, entry, "queue " + trigger.Queue.From}, at: value(pointer + "/queue/batch"), id: trigger.Queue.From, index: i})
		}
	})
	return out
}

// singletons: an entry on the target that says it is one. An entry that is one because it
// uses a volume is refused for the volume.
func singletons(s *support, t *TargetFacts) []instance {
	var out []instance
	entries := s.asking(t)
	if !s.work.take(len(entries)) {
		return nil
	}
	for _, id := range entries {
		if stated := s.d.Entries[id].Singleton; stated != nil && *stated && t.Holds(id) {
			out = append(out, instance{about: Subject{OfEntry, id, "singleton"}, at: value(at("entries", id, "singleton"))})
		}
	}
	return out
}

// ofType gives the resources of a type that no target provides.
func ofType(kind definition.ResourceType) func(*support, *TargetFacts) []instance {
	return func(s *support, _ *TargetFacts) []instance {
		if !s.work.take(len(s.facts.resourceIDs)) {
			return nil
		}
		var out []instance
		for _, id := range s.facts.resourceIDs {
			if s.facts.resources[id].Type == kind {
				out = append(out, instance{about: Subject{OfResource, id, "type"}, at: value(at("resources", id, "type")), id: id})
			}
		}
		return out
	}
}

// languageOfProvider returns the language of the provider of a wagon.
func (s *support) languageOfProvider(wagon string) (string, bool) {
	provider, ok := s.facts.wagons[wagon].Provider.Get()
	if !ok {
		return "", false
	}
	return s.facts.entries[provider].Language.Get()
}

// providerNotApart: the provider's language has an SDK, and Caravan does not yet make what
// serves a wagon from it. Python is told by itself.
func providerNotApart(python bool) func(*support, *TargetFacts, string, definition.WagonPlacement) (instance, bool) {
	return func(s *support, _ *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
		language, ok := s.languageOfProvider(wagon)
		return instance{}, ok && hasSDK(language) && !sdks[language].runsApart && (language == "python") == python
	}
}

func providerNoFunction(s *support, _ *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	language, ok := s.languageOfProvider(wagon)
	return instance{}, ok && hasSDK(language) && !sdks[language].servesFunction
}

func providerNoSDK(s *support, _ *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	language, ok := s.languageOfProvider(wagon)
	return instance{}, ok && !hasSDK(language)
}

// calledFromOutside: a caller that the wagon declares has other code than the provider,
// whether or not it is on the target.
func calledFromOutside(s *support, _ *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	relation, ok := s.facts.wagons[wagon].Relation.Get()
	return instance{}, ok && relation == Across
}

// interfaceStated: the wagon states an interface that no caller needs, on any target. Where
// the language of a caller is not known, it could need it.
func interfaceStated(s *support, _ *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	w := s.facts.wagons[wagon]
	needed, ok := w.NeedsInterface.Get()
	if !ok || needed || w.WithoutLanguage > 0 || s.d.Seams[wagon].Interface == nil {
		return instance{}, false
	}
	return instance{about: Subject{OfWagon, wagon, "interface"}, at: value(at("seams", wagon, "interface"))}, true
}

// unsuitedOf returns the callers of a wagon that cannot do what others can. All wagons that
// every entry calls share one answer.
func (s *support) unsuitedOf(wagon string) unsuited {
	callers, ok := s.facts.wagons[wagon].Callers.Get()
	if !ok {
		return unsuited{}
	}
	k := wagon
	if callers.every {
		k = ""
	}
	if out, ok := s.unsuited[k]; ok {
		return out
	}
	out := unsuited{places: map[string]int{}}
	if s.work.take(callers.Len()) {
		for id := range callers.All() {
			if out.add(id, s.facts.entries[id].Language) {
				out.places[id] = len(out.places)
			}
		}
	}
	if s.unsuited == nil {
		s.unsuited = map[string]unsuited{}
	}
	s.unsuited[k] = out
	return out
}

// unsuitedOn returns those of them that get the wagon's address on a target. It looks at them, or
// at what the target runs where that is less.
func (s *support) unsuitedOn(t *TargetFacts, wagon string) unsuited {
	all := s.unsuitedOf(wagon)
	if !t.entriesStated || len(all.places) == 0 {
		return all
	}
	every := s.facts.wagons[wagon].Callers.value.every
	if out, ok := s.receivers[t.id]; ok && every {
		return out
	}
	var out unsuited
	if len(t.entryIDs)+len(t.serving) < len(all.places) {
		there := slices.DeleteFunc(slices.Clone(s.running(t)), func(id string) bool { _, one := all.places[id]; return !one })
		slices.SortFunc(there, func(a, b string) int { return cmp.Compare(all.places[a], all.places[b]) })
		for _, id := range there {
			out.add(id, s.facts.entries[id].Language)
		}
	} else if s.work.take(len(all.places)) {
		absent := func(id string) bool { return !s.runs(t, id) }
		out.function = slices.DeleteFunc(slices.Clone(all.function), absent)
		out.sdk = slices.DeleteFunc(slices.Clone(all.sdk), absent)
	}
	if every {
		if s.receivers == nil {
			s.receivers = map[string]unsuited{}
		}
		s.receivers[t.id] = out
	}
	return out
}

func callersOfFunction(s *support, t *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	callers := s.unsuitedOn(t, wagon).function
	return instance{callers: callers}, len(callers) > 0
}

func callersNoSDK(s *support, t *TargetFacts, wagon string, _ definition.WagonPlacement) (instance, bool) {
	callers := s.unsuitedOn(t, wagon).sdk
	return instance{callers: callers}, len(callers) > 0
}

// localResources: a resource that the target would run an engine for. A type that no target
// provides has a row of its own.
func localResources(s *support, t *TargetFacts) []instance {
	if !s.work.take(len(s.facts.resourceIDs)) {
		return nil
	}
	var out []instance
	for _, id := range s.facts.resourceIDs {
		if _, provided := modes[s.facts.resources[id].Type]; !provided {
			continue
		}
		fact := t.Composition(id)
		composition, ok := fact.Get()
		if _, runs := t.modeOf(composition); !ok || runs {
			continue
		}
		p := value(fact.Origin().Pointer)
		if !fact.Origin().Stated {
			p = value(at("resources", id))
		}
		out = append(out, instance{about: Subject{OfResource, id, "composition"}, at: p, id: id, from: fact.Origin()})
	}
	return out
}

// withoutEntry: the target states a map of its entries with nothing in it.
func withoutEntry(s *support, t *TargetFacts) []instance {
	if stated := s.d.Targets[t.id].Entries; stated == nil || len(stated) > 0 {
		return nil
	}
	return []instance{{about: Subject{OfTarget, t.id, "entries"}, at: value(at("targets", t.id, "entries"))}}
}

// unitsOfSeveralEngines: units that would need two values of the setting that tells a process
// its engine. All that have the code of one entry have one cause.
func unitsOfSeveralEngines(s *support, t *TargetFacts) []instance {
	if !s.work.take(len(s.lacks[t.id])) {
		return nil
	}
	of := map[Subject]*instance{}
	for _, l := range s.lacks[t.id] {
		if l.what != lacksOneSelector {
			continue
		}
		entry := l.about.ID
		if l.about.Kind == OfWagon {
			entry = s.facts.wagons[l.about.ID].Provider.value
		}
		about := Subject{OfEntry, entry, "selector " + l.about.Part}
		if of[about] == nil {
			of[about] = &instance{about: about, at: value(at("entries", entry)), id: l.about.Part}
		}
		of[about].units = append(of[about].units, Subject{Kind: l.about.Kind, ID: l.about.ID})
	}
	var out []instance
	for one := range maps.Values(of) {
		out = append(out, *one)
	}
	return out
}

// asked says of each key of a resource that no target applies whether it asks for something
// else than what there is without it.
var asked = []struct {
	key  string
	asks func(definition.Resource) bool
}{
	{"version", func(r definition.Resource) bool { return r.Version != nil }},
	{"extensions", func(r definition.Resource) bool { return len(r.Extensions) > 0 }},
	{"retention", func(r definition.Resource) bool { return r.Retention != nil }},
	{"max_message_bytes", func(r definition.Resource) bool { return r.MaxMessageBytes != nil }},
	{"public_read", func(r definition.Resource) bool { return r.PublicRead != nil && *r.PublicRead }},
}

// properties: a key of a resource that no target applies, and an engine that none has. There
// is one for each key. A key that the type does not have breaks a rule, and is not looked at.
func properties(s *support, t *TargetFacts) []instance {
	if !s.work.take(len(s.facts.resourceIDs)) {
		return nil
	}
	var out []instance
	for _, id := range s.facts.resourceIDs {
		stated, kind := s.d.Resources[id], s.facts.resources[id].Type
		for _, k := range asked {
			if k.asks(stated) && hasKey(kind, k.key) {
				out = append(out, instance{about: Subject{OfResource, id, k.key}, at: value(at("resources", id, k.key)), id: id})
			}
		}
		fact := t.Variant(id)
		if variant, ok := fact.Get(); ok && variant != "" && !runsEngine(kind, variant) {
			out = append(out, instance{about: Subject{OfResource, id, "variant"}, at: value(fact.Origin().Pointer), id: id, from: fact.Origin()})
		}
	}
	return out
}

// hasKey says whether a type has one of the keys that belong to some types.
func hasKey(t definition.ResourceType, key string) bool {
	return slices.ContainsFunc(typedKeys, func(k typedKey) bool { return k.key == key && slices.Contains(k.types, t) })
}

// withoutBackend: a target that creates something at the cloud provider, and would keep its
// state in a local file.
func withoutBackend(s *support, t *TargetFacts) []instance {
	if t.backend.origin.Stated || t.runtime != definition.RuntimeAWS && !t.passthrough {
		return nil
	}
	return []instance{{about: Subject{OfTarget, t.id, "backend"}, at: value(at("targets", t.id))}}
}

// onSomeTarget says whether any target of the definition has an entry.
func (s *support) onSomeTarget(entry string) bool {
	if s.somewhere == nil {
		s.somewhere = map[string]bool{}
		for _, id := range s.facts.targetIDs {
			stated := s.d.Targets[id].Entries
			if !s.work.take(1 + len(stated)) {
				break
			}
			for held := range stated {
				s.somewhere[held] = true
			}
			if stated == nil {
				s.somewhere[""] = true // every entry
			}
		}
	}
	return s.somewhere[""] || s.somewhere[entry]
}

// lastFunction says whether a target is the only one of the definition that places a wagon as
// a function.
func (s *support) lastFunction(t *TargetFacts, wagon string) bool {
	if s.functions == nil {
		s.functions = map[string]int{}
		for _, id := range s.facts.targetIDs {
			stated := s.d.Targets[id].Seams
			if !s.work.take(1 + len(stated)) {
				break
			}
			for placed, placement := range stated {
				if placement == definition.WagonFunction {
					s.functions[placed]++
				}
			}
		}
	}
	return s.functions[wagon] == 1 && s.d.Targets[t.id].Seams[wagon] == definition.WagonFunction
}
