package resolve

import (
	"fmt"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// definitionRules are the rules about the definition alone. Each runs once,
// whichever targets are selected. A rule reads the facts, stays silent where one it
// needs is not known, and does not depend on the rules before it.
var definitionRules = []func(*check){
	sharedIDs,
	defaultTarget,
	usesOfEntries,
	triggersOfEntries,
	singletonWithVolume,
	keysOfTypes,
	variantsOfResources,
	extensionsOnce,
	idOfSecrets,
	providers,
	callersOfWagons,
	serviceNames,
	interfaces,
	functionStages,
	sourcesOfEntries,
	languagesWithoutSDK,
}

// nameRules are the rules about the names of settings that hold on every target. They run
// after what each target gets was worked out.
var nameRules = []func(*check){
	detailsOfSettings,
	reservedSettings,
	suffixesOfWagons,
}

// sharedIDs: entries, resources and secrets share one set of ids. The finding is
// at the later one, in that order.
func sharedIDs(c *check) {
	report := func(kind Kind, id string, others ...Kind) {
		n := nouns[kind]
		var names []string
		for _, other := range others {
			names = append(names, nouns[other].a)
		}
		k := key(at(n.section, id))
		c.raise(diag.DefinitionDuplicateID, "", Subject{Kind: kind, ID: id}, k,
			fmt.Sprintf("%s names %s and also %s", c.words.idOr(k.pointer, "this id"), n.a, strings.Join(names, " and ")),
			advice{rule: "entries, resources and secrets share one set of ids, in which each has its own"})
	}
	if !c.work.take(len(c.facts.resourceIDs) + len(c.facts.secretIDs)) {
		return
	}
	for _, id := range c.facts.resourceIDs {
		if _, ok := c.d.Entries[id]; ok {
			report(OfResource, id, OfEntry)
		}
	}
	for _, id := range c.facts.secretIDs {
		var others []Kind
		if _, ok := c.d.Entries[id]; ok {
			others = append(others, OfEntry)
		}
		if _, ok := c.d.Resources[id]; ok {
			others = append(others, OfResource)
		}
		if len(others) > 0 {
			report(OfSecret, id, others...)
		}
	}
}

// defaultTarget: default_target names a target, whichever is selected.
func defaultTarget(c *check) {
	name := c.d.DefaultTarget
	if name == nil {
		return
	}
	if _, ok := c.d.Targets[*name]; ok {
		return
	}
	p := value(at("default_target"))
	c.raise(diag.DefinitionUnknownTarget, "", Subject{Kind: OfDefinition, Part: "default_target"}, p,
		`"default_target" is `+c.words.name(p.pointer, *name)+", which is not a target",
		c.oneOf(`"default_target" is the id of a target`, OfTarget, c.facts.targetIDs, p, leadsOf.DefaultTarget...))
}

// oneOf advises to write one of some ids at a place.
func (c *check) oneOf(rule string, kind Kind, ids []string, p part, leads ...Lead) advice {
	return advice{rule: rule, fixes: choosingID(p.pointer, "the id of "+nouns[kind].a, kind, ids, leads...)}
}

// usesOfEntries: an item of uses names a resource or a secret, with an access its
// type allows, and is there once.
func usesOfEntries(c *check) {
	for _, id := range c.facts.entryIDs {
		uses := c.d.Entries[id].Uses
		if !c.work.take(1 + len(uses)) {
			return
		}
		pointer := at("entries", id, "uses")
		for i, u := range uses {
			c.use(id, u, item(pointer, i))
		}
		c.repeats(repeated(uses, writtenUse), `"uses" of `+c.words.the(OfEntry, id), pointer,
			func(i int) Subject {
				return Subject{Kind: OfEntry, ID: id, Part: "uses " + usedID(uses[i])}
			})
	}
}

func (c *check) use(entry string, u definition.Use, pointer string) {
	id, named := usedID(u), value(pointer)
	if u.Grant != nil {
		named = value(pointer + "/resource")
	}
	about := Subject{Kind: OfEntry, ID: entry, Part: "uses " + id}
	r, isResource := c.facts.Resource(id)
	_, isSecret := c.d.Secrets[id]
	if !isResource && !isSecret {
		a := advice{rule: `an item of "uses" names a resource or a secret`,
			fixes: choosingID(named.pointer, "the id of a resource or a secret of this definition", "", c.usable(),
				leadsOf.Use...)}
		c.raise(diag.DefinitionUnknownReference, "", about, named,
			fmt.Sprintf("%s uses %s, which is neither a resource nor a secret", c.words.the(OfEntry, entry), c.words.name(named.pointer, id)), a)
		return
	}
	if u.Grant == nil {
		return
	}
	var allowed []definition.Access
	if isResource {
		allowed = accesses[r.Type]
	}
	if slices.Contains(allowed, u.Grant.Access) {
		return
	}
	access := value(pointer + "/access")
	what := "a secret does not have"
	if isResource {
		what = "a resource of " + c.typeOf(id, r.Type) + " does not have"
	}
	a := advice{rule: "the accesses are " + byType(accesses) + "; a secret has none"}
	if len(allowed) > 0 {
		a.fixes = setting(access.pointer, allowed, leadsOf.Access...)
	} else {
		a.fixes = []Fix{settingValue(pointer, id, leadsOf.Access...)}
	}
	c.raise(diag.DefinitionAccessNotAllowed, "", about, access,
		fmt.Sprintf("%s uses %s with %s, which %s", c.words.the(OfEntry, entry), c.words.name(named.pointer, id),
			c.words.valueAs("the access", access.pointer, string(u.Grant.Access), "an access"), what), a)
}

// typeOf names the type of a resource: the type "queue", or its type.
func (c *check) typeOf(resource string, t definition.ResourceType) string {
	return c.words.valueAs("the type", at("resources", resource, "type"), string(t), "its type")
}

// valueAs names a value with a word before it, or gives other words where it is
// withheld.
func (w words) valueAs(word, pointer, text, instead string) string {
	if t := w.view.Value(pointer, text); t.Shown() {
		return word + " " + quote(t.String())
	}
	return instead
}

// use is an item of uses as it is written. The same resource named in two ways is
// written twice and is no repeat.
type use struct {
	id    string
	grant definition.Grant
}

func writtenUse(u definition.Use) use {
	if u.Grant != nil {
		return use{grant: *u.Grant}
	}
	return use{id: u.ID}
}

// repeat is an item of a list that is there before.
type repeat struct{ index, first int }

func repeated[T any, K comparable](items []T, written func(T) K) []repeat {
	if len(items) < 2 {
		return nil
	}
	var out []repeat
	first := make(map[K]int, len(items))
	for i, x := range items {
		k := written(x)
		if j, ok := first[k]; ok {
			out = append(out, repeat{i, j})
		} else {
			first[k] = i
		}
	}
	return out
}

func asWritten(s string) string { return s }

// repeats raises a finding for each repeat in a list, which is named in words.
func (c *check) repeats(found []repeat, name, pointer string, about func(i int) Subject) {
	for _, r := range found {
		p := value(item(pointer, r.index))
		c.raise(diag.DefinitionDuplicateItem, "", about(r.index), p,
			fmt.Sprintf("item %d of %s is the same as item %d", r.index+1, name, r.first+1),
			advice{rule: "this list holds each item once", fixes: removing(p.pointer)})
	}
}

// triggersOfEntries: a queue trigger takes from a queue, a schedule and its time
// zone are ones the format accepts, and no trigger is there twice.
func triggersOfEntries(c *check) {
	for _, id := range c.facts.entryIDs {
		triggers := c.d.Entries[id].Triggers
		if !c.work.take(1 + len(triggers)) {
			return
		}
		http, several, queues := -1, false, map[string]seenTrigger{}
		for i, t := range triggers {
			pointer := item(at("entries", id, "triggers"), i)
			if t.HTTP != nil {
				if http < 0 {
					http = i
				} else {
					c.secondTrigger(id, http, i, several, Subject{Kind: OfTrigger, ID: id, Part: "http"})
					several = true
				}
			}
			if t.Queue != nil {
				about := Subject{Kind: OfTrigger, ID: id, Part: "queue " + t.Queue.From}
				if seen, ok := queues[t.Queue.From]; ok {
					c.secondTrigger(id, seen.first, i, seen.several, about)
					queues[t.Queue.From] = seenTrigger{seen.first, true}
				} else {
					queues[t.Queue.From] = seenTrigger{first: i}
				}
				c.queueTrigger(id, i, t.Queue.From, pointer+"/queue/from", about)
			}
			if t.Cron != nil {
				c.cronTrigger(id, i, *t.Cron, pointer+"/cron")
			}
		}
	}
}

// seenTrigger is the first trigger for a queue, and whether there was another since.
type seenTrigger struct {
	first   int
	several bool
}

// secondTrigger refuses a trigger where the entry has one of its kind. With several before
// it, taking the first one out would leave the others, so that is not told.
func (c *check) secondTrigger(entry string, first, second int, several bool, about Subject) {
	triggers := at("entries", entry, "triggers")
	one, other := c.d.Entries[entry].Triggers[first], c.d.Entries[entry].Triggers[second]
	p := value(item(triggers, second))
	message := fmt.Sprintf(`%s is an "http" trigger, and so is trigger %d`, c.words.trigger(entry, second), first+1)
	a := advice{rule: `an entry has one "http" trigger at most`}
	same := false
	if one.HTTP != nil && other.HTTP != nil {
		same = equal(one.HTTP.Port, other.HTTP.Port)
	} else {
		message = fmt.Sprintf("%s takes from the same queue as trigger %d", c.words.trigger(entry, second), first+1)
		a.rule = "an entry has one trigger for a queue at most"
		same = batchOf(*one.Queue) == batchOf(*other.Queue)
	}
	a.before, a.fixes = "the two state the same: ", removing(p.pointer)
	switch {
	case !same && several:
		a.before = "the two state different things; if the other is the one to keep, "
	case !same:
		a.before = ""
		a.between.before = "the two state different things, so decide which one stays: "
		a.partly = "the two state different things; if the other is the one to keep, "
		a.fixes = append(removing(item(triggers, first)), a.fixes...)
	}
	c.raise(diag.DefinitionDuplicateTrigger, "", about, p, message, a)
}

// batchOf returns how many messages a trigger takes at a time, which is one unless it
// says another number.
func batchOf(t definition.QueueTrigger) int {
	if t.Batch == nil {
		return 1
	}
	return int(*t.Batch)
}

func equal[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (c *check) queueTrigger(entry string, i int, from, pointer string, about Subject) {
	r, ok := c.facts.Resource(from)
	if ok && r.Type == definition.ResourceQueue {
		return
	}
	code, what := diag.DefinitionUnknownReference, "which is not a resource"
	if ok {
		code, what = diag.DefinitionNotAQueue, "which is not a queue"
	}
	a := advice{rule: `"from" names a resource of the type "queue"`,
		fixes: choosingID(pointer, "the id of a queue", OfResource, c.queues(), leadsOf.Queue...)}
	c.raise(code, "", about, value(pointer),
		fmt.Sprintf("%s takes messages from %s, %s", c.words.trigger(entry, i), c.words.name(pointer, from), what), a)
}

// usable returns the ids of the resources and the secrets, the resources first.
func (c *check) usable() []string {
	if c.usableIDs == nil && c.work.take(len(c.facts.resourceIDs)+len(c.facts.secretIDs)) {
		c.usableIDs = append(append([]string{}, c.facts.resourceIDs...), c.facts.secretIDs...)
	}
	return c.usableIDs
}

// queues returns the ids of the queues of the definition. They are looked for once.
func (c *check) queues() []string {
	if c.queueIDs == nil && c.work.take(len(c.facts.resourceIDs)) {
		c.queueIDs = []string{}
		for _, id := range c.facts.resourceIDs {
			if c.facts.resources[id].Type == definition.ResourceQueue {
				c.queueIDs = append(c.queueIDs, id)
			}
		}
	}
	return c.queueIDs
}

func (c *check) cronTrigger(entry string, i int, cron definition.CronTrigger, pointer string) {
	about := Subject{Kind: OfTrigger, ID: entry, Part: "cron " + cron.Path}
	if fault, ok := checkSchedule(cron.Schedule); !ok {
		c.scheduleRefused(entry, i, cron.Schedule, pointer+"/schedule", about, fault)
	}
	if cron.Timezone != nil && !zoneKnown(*cron.Timezone) {
		p := value(pointer + "/timezone")
		fixes := choosing(p.pointer, Choice{What: "the name of a time zone", Examples: listOf("Europe/Paris", "UTC")})
		// The right spelling is made from what is written, and shown only with it.
		if name, ok := zoneSpelling(*cron.Timezone); ok && c.words.view.Value(p.pointer, name).Shown() {
			fixes = setting(p.pointer, []string{name})
		}
		c.raise(diag.DefinitionCronTimezone, "", about, p,
			fmt.Sprintf("%s has %s, which is not a known one", c.words.trigger(entry, i), c.words.valueAs("the time zone", p.pointer, *cron.Timezone, "a time zone")),
			advice{rule: "a time zone is a name of the IANA database, in the letter case it has there", fixes: fixes})
	}
}

func (c *check) scheduleRefused(entry string, i int, schedule, pointer string, about Subject, fault scheduleFault) {
	p := value(pointer)
	c.raise(diag.DefinitionCronSchedule, "", about, p,
		fmt.Sprintf("%s of %s is not accepted: %s", c.words.valueAs("the schedule", p.pointer, schedule, "the schedule"), c.words.trigger(entry, i), fault.Message),
		advice{rule: "a schedule has five fields: minute, hour, day of the month, month and day of the week", fixes: choosing(pointer, Choice{Told: fault.Hint})})
}

// singletonWithVolume: an entry that uses a volume is a singleton, so it cannot
// say that it is not.
func singletonWithVolume(c *check) {
	for _, id := range c.facts.entryIDs {
		if !c.work.take(1) {
			return
		}
		if _, ok := c.facts.entries[id].Singleton.Get(); ok {
			continue
		}
		p := key(at("entries", id, "singleton"))
		c.raise(diag.DefinitionKeyWithoutEffect, "", Subject{Kind: OfEntry, ID: id, Part: "singleton"}, p,
			fmt.Sprintf(`%s uses a volume, so a "singleton" of false cannot act`, c.words.the(OfEntry, id)),
			advice{rule: "an entry that uses a volume never runs as two instances at once", fixes: removing(p.pointer, leadsOf.NoSingleton...)})
	}
}

// keysOfTypes: some keys of a resource belong to some types.
func keysOfTypes(c *check) {
	for _, id := range c.facts.resourceIDs {
		if !c.work.take(1) {
			return
		}
		r := c.d.Resources[id]
		for _, k := range typedKeys {
			if !k.stated(r) || slices.Contains(k.types, r.Type) {
				continue
			}
			p := key(at("resources", id, k.key))
			name := c.words.keyOr(p.pointer, "a key")
			c.raise(diag.DefinitionKeyNotForType, "", Subject{Kind: OfResource, ID: id, Part: k.key}, p,
				fmt.Sprintf("%s has %s, which a resource of %s does not have", c.words.the(OfResource, id), name, c.typeOf(id, r.Type)),
				advice{rule: quote(k.key) + " is a key of a resource of the type " + list(k.types, "or"), fixes: removing(p.pointer)})
		}
	}
}

// variantAdvice advises on a variant that a type does not have, with the places
// where another one is written and what is taken out when there is none, and with what
// another one can lead to.
func (c *check) variantAdvice(t definition.ResourceType, written, removed string, leads []Lead) advice {
	a := advice{rule: "the variants are " + byType(variants), fixes: reaching(c.ofEngines(t), setting(written, variants[t], leads...))}
	if len(a.fixes) == 0 {
		a.fixes = removing(removed)
	}
	return a
}

// variantsOfResources: a resource names an engine of its type.
func variantsOfResources(c *check) {
	for _, id := range c.facts.resourceIDs {
		if !c.work.take(1) {
			return
		}
		r := c.facts.resources[id]
		if r.variant == "" || variantLegal(r.Type, r.variant) {
			continue
		}
		pointer := at("resources", id, "variant")
		c.raise(diag.DefinitionVariantNotLegal, "", Subject{Kind: OfResource, ID: id, Part: "variant"}, value(pointer),
			fmt.Sprintf("%s has %s, which a resource of %s does not have", c.words.the(OfResource, id),
				c.words.valueAs("the variant", pointer, string(r.variant), "a variant"), c.typeOf(id, r.Type)),
			c.variantAdvice(r.Type, pointer, pointer, leadsOf.Variant))
	}
}

// extensionsOnce: a database lists an extension once.
func extensionsOnce(c *check) {
	for _, id := range c.facts.resourceIDs {
		extensions := c.d.Resources[id].Extensions
		if !c.work.take(1 + len(extensions)) {
			return
		}
		c.repeats(repeated(extensions, asWritten), `"extensions" of `+c.words.the(OfResource, id), at("resources", id, "extensions"),
			func(i int) Subject { return Subject{Kind: OfResource, ID: id, Part: "extensions " + extensions[i]} })
	}
}

// idOfSecrets: the id of a secret is an entry of a store, and says nothing of one
// that does not come from there.
func idOfSecrets(c *check) {
	for _, id := range c.facts.secretIDs {
		if !c.work.take(1) {
			return
		}
		s := c.d.Secrets[id]
		if s.ID == nil || s.From != nil && *s.From == definition.SecretFromStore {
			continue
		}
		whole := at("secrets", id)
		p := key(whole + "/id")
		c.raise(diag.DefinitionKeyWithoutEffect, "", Subject{Kind: OfSecret, ID: id, Part: "id"}, p,
			fmt.Sprintf(`%s does not come from a store, so its "id" cannot act`, c.words.the(OfSecret, id)),
			advice{rule: `"id" names an entry of a secret store, and acts only where "from" is "store"`,
				fixes:   append(removing(p.pointer), setting(whole+"/from", []definition.SecretSource{definition.SecretFromStore})...),
				between: struct{ before, after string }{after: ", whichever says where the secret comes from"}})
	}
}

// providers: a wagon names the entry that implements it, unless there is only one.
func providers(c *check) {
	for _, id := range c.facts.wagonIDs {
		if !c.work.take(1) {
			return
		}
		provider := c.facts.wagons[id].Provider
		if _, ok := provider.Get(); ok {
			continue
		}
		about := Subject{Kind: OfWagon, ID: id, Part: "provider"}
		if provider.Origin().Stated {
			p := value(at("seams", id, "provider"))
			a := c.oneOf(`"provider" is the id of an entry`, OfEntry, c.facts.entryIDs, p, leadsOf.Provider...)
			a.fixes = reaching(c.ofWagon(id), a.fixes)
			c.raise(diag.DefinitionUnknownReference, "", about, p,
				fmt.Sprintf("%s names %s as its provider, which is not an entry", c.words.the(OfWagon, id), c.words.name(p.pointer, *c.d.Seams[id].Provider)),
				a)
		} else {
			p := value(at("seams", id))
			c.raise(diag.DefinitionProviderRequired, "", about, p,
				fmt.Sprintf("%s states no provider, and the definition has %d entries", c.words.the(OfWagon, id), len(c.facts.entryIDs)),
				advice{rule: `with more than one entry, "provider" says which one implements the wagon`,
					fixes: reaching(c.ofWagon(id), choosingID(p.pointer+"/provider", "the id of the entry that implements the wagon", OfEntry, c.facts.entryIDs, leadsOf.Provider...))})
		}
	}
}

// callersOfWagons: callers are entries, each there once.
func callersOfWagons(c *check) {
	for _, id := range c.facts.wagonIDs {
		callers := c.d.Seams[id].Callers
		if !c.work.take(1 + len(callers)) {
			return
		}
		pointer := at("seams", id, "callers")
		about := func(i int) Subject { return Subject{Kind: OfWagon, ID: id, Part: "callers " + callers[i]} }
		for i, caller := range callers {
			if _, ok := c.facts.entries[caller]; ok {
				continue
			}
			p := value(item(pointer, i))
			a := c.oneOf(`an item of "callers" is the id of an entry`, OfEntry, c.facts.entryIDs, p, leadsOf.Caller...)
			a.fixes = reaching(c.ofWagon(id), a.fixes)
			c.raise(diag.DefinitionUnknownReference, "", about(i), p,
				fmt.Sprintf("%s lists %s as a caller, which is not an entry", c.words.the(OfWagon, id), c.words.name(p.pointer, caller)),
				a)
		}
		c.repeats(repeated(callers, asWritten), `"callers" of `+c.words.the(OfWagon, id), pointer, about)
	}
}

// serviceNames: the name made from a wagon's own is short enough for a service.
func serviceNames(c *check) {
	for _, id := range c.facts.wagonIDs {
		if !c.work.take(1) {
			return
		}
		if _, ok := c.facts.wagons[id].ServiceName.Get(); ok {
			continue
		}
		p := value(at("seams", id))
		c.raise(diag.DefinitionInvalidName, "", Subject{Kind: OfWagon, ID: id, Part: "service_name"}, p,
			fmt.Sprintf(`%s states no "service_name", and the one made from its own name is longer than %d characters`, c.words.the(OfWagon, id), maxServiceName),
			advice{rule: fmt.Sprintf(`the name of a service has at most %d characters; without "service_name" it is the wagon's name in lowercase, with "-" between its words`, maxServiceName),
				fixes: choosing(p.pointer+"/service_name", Choice{What: fmt.Sprintf("a name of at most %d characters", maxServiceName)},
					leadsOf.ServiceName...)})
	}
}

// callersPart is what an edit of a wagon's callers touches: the list, or the wagon
// that lacks it. A finding about the callers stands there too.
func (c *check) callersPart(wagon string) part {
	if from := c.facts.wagons[wagon].Callers.Origin(); from.Stated {
		return value(from.Pointer)
	}
	return value(at("seams", wagon))
}

// interfaces: a wagon states its interface when a caller cannot do without the
// description of it.
func interfaces(c *check) {
	for _, id := range c.facts.wagonIDs {
		if !c.work.take(1) {
			return
		}
		w := c.facts.wagons[id]
		if needed, _ := w.NeedsInterface.Get(); !needed || c.d.Seams[id].Interface != nil {
			continue
		}
		p := value(at("seams", id))
		message := fmt.Sprintf(`%s states no "interface", and `, c.words.the(OfWagon, id))
		a := advice{rule: `a caller that has other code than the provider, or a language with no SDK, needs the wagon's description, which "interface" names`,
			fixes: choosing(p.pointer+"/interface", Choice{What: "the path of the wagon's description"})}
		if w.Outside > 0 {
			message += "is called from outside its provider's code, by " + c.outsideCallers(id)
		} else {
			message += "is called from a language that Caravan has no SDK for, by " + c.callersWithoutSDK(id)
		}
		// Taking the outside callers from it mends nothing while another needs the
		// description as well.
		if w.WithoutSDK == 0 {
			a.fixes = append(a.fixes, c.insideAlone(id))
		}
		c.raise(diag.DefinitionInterfaceRequired, "", Subject{Kind: OfWagon, ID: id, Part: "interface"}, p, message, a)
	}
}

// insideAlone is the fix that leaves a wagon only the callers that have its
// provider's code.
func (c *check) insideAlone(wagon string) Fix {
	k, callers := c.outsideKey(wagon)
	ids, ok := c.inside[k]
	if !ok {
		c.work.take(callers.Len())
		stay := []any{}
		for id := range callers.All() {
			if c.facts.entries[id].Code.value == k.home {
				stay = append(stay, id)
			}
		}
		if c.inside == nil {
			c.inside = map[outsideKey]any{}
		}
		ids = edit.Freeze(stay)
		c.inside[k] = ids
	}
	fix := settingValue(at("seams", wagon, "callers"), ids, leadsOf.CallersInside...)
	fix.Reaches = c.ofWagon(wagon)
	return fix
}

// callersWithoutSDK names the callers of a wagon whose language has no SDK.
func (c *check) callersWithoutSDK(wagon string) string {
	w := c.facts.wagons[wagon]
	ids := w.Callers.value.ids
	if w.Callers.value.every {
		ids = c.facts.withoutSDK
	}
	var shown []string
	seen := 0
	for _, id := range ids {
		if !c.work.take(1) || seen == maxNamed {
			break
		}
		if !c.facts.entries[id].withoutSDK() {
			continue
		}
		seen++
		if t := c.words.view.Key(at("entries", id)); t.Shown() {
			shown = append(shown, t.String())
		}
	}
	return several(OfEntry, shown, w.WithoutSDK)
}

// outsideKey tells which wagons have the same callers inside and outside their
// provider's code: those that list no callers and have one code set, and else each
// its own.
type outsideKey struct {
	home  CodeSet
	wagon string
}

func (c *check) outsideKey(wagon string) (outsideKey, Callers) {
	w := c.facts.wagons[wagon]
	k := outsideKey{home: c.facts.entries[w.Provider.value].Code.value}
	if !w.Callers.value.every {
		k.wagon = wagon
	}
	return k, w.Callers.value
}

// maxNamed is how many callers a message names.
const maxNamed = 5

// outsideCallers names the callers of a wagon that are outside its provider's code.
func (c *check) outsideCallers(wagon string) string {
	w := c.facts.wagons[wagon]
	k, callers := c.outsideKey(wagon)
	if text, ok := c.outside[k]; ok {
		return text
	}
	var shown []string
	c.work.take(callers.Len())
	seen := 0
	for id := range c.facts.OutsideCallers(wagon) {
		if seen++; seen > maxNamed {
			break
		}
		if t := c.words.view.Key(at("entries", id)); t.Shown() {
			shown = append(shown, t.String())
		}
	}
	text := several(OfEntry, shown, w.Outside)
	if c.outside == nil {
		c.outside = map[outsideKey]string{}
	}
	c.outside[k] = text
	return text
}

// functionStages: function_stage says something of a wagon that some target, any of
// the definition's, places as a function.
func functionStages(c *check) {
	functions := map[string]bool{}
	for _, id := range c.facts.targetIDs {
		seams := c.d.Targets[id].Seams
		if !c.work.take(1 + len(seams)) {
			return
		}
		for wagon, placement := range seams {
			if placement == definition.WagonFunction {
				functions[wagon] = true
			}
		}
	}
	for _, id := range c.facts.wagonIDs {
		if !c.work.take(1) {
			return
		}
		if c.d.Seams[id].FunctionStage == nil || functions[id] {
			continue
		}
		p := key(at("seams", id, "function_stage"))
		c.raise(diag.DefinitionKeyWithoutEffect, "", Subject{Kind: OfWagon, ID: id, Part: "function_stage"}, p,
			fmt.Sprintf(`no target places %s as a function, so its "function_stage" cannot act`, c.words.the(OfWagon, id)),
			advice{rule: `"function_stage" acts only where a target places the wagon as a "function"`, fixes: removing(p.pointer)})
	}
}
