package resolve

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/paulxiep/caravan/definition"
)

// What is told of each refusal. Which there are is in support.go, and what the author can do
// instead is in alternatives.go.

// refuse raises a finding for each thing that a target refuses. It runs once what the target
// gets was worked out, and reads what is lacking there.
func (c *check) refuse(t *TargetFacts) {
	for _, r := range rows {
		for _, in := range c.support.cases(r, t) {
			if c.work.exhausted() {
				return
			}
			var out ways
			if ways, ok := waysOut[r.refusal]; ok {
				out = ways(c, t, in)
			}
			message, a := tellOf[r.refusal](c, t, in, out)
			a.fixes = out.fixes
			if a.rule == "" {
				a.rule = nothingEqual
			}
			c.raise(r.code, t.id, in.about, in.at, message, a)
		}
	}
}

const nothingEqual = "it is not supported yet, and nothing else in a definition does the same"

// telling gives the message of a refusal, and its advice without the fixes.
type telling func(*check, *TargetFacts, instance, ways) (string, advice)

var tellOf = map[refusal]telling{
	externalEntry: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		after := ": Caravan then runs what someone else ran before"
		switch {
		case c.in.Compose == nil:
			after += ", from a service of its id in a compose file, and there is none"
		case c.noService(in.about.ID):
			after += ", from a service of its id in the compose file, which is not there"
		}
		return c.on(t) + c.words.the(OfEntry, in.about.ID) + ` is placed "external", which is not supported yet`,
			advice{rule: "an entry that someone else runs is not supported yet", after: after}
	},
	externalWagon: func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		a := advice{rule: "a wagon that someone else runs is not supported yet", after: "; Caravan then runs what someone else ran before"}
		a.after += c.serviceMissing(t, in, w)
		if len(w.fixes) > 0 {
			return c.placedAs(t, in) + ", which is not supported yet", a
		}
		switch apart := c.support.refusesWagon(t, in.about.ID, definition.WagonContainer); {
		case apart && w.inside == outsideCode:
			a.rule += `, and neither other placement can be used: this target does not support it in a "container" either, and ` + c.toInside(in, w)
		case apart:
			a.rule += `, and this target does not support it in a "container" either; ` + c.toInside(in, w)
		default:
			a.rule += "; in which other way it can run depends on its provider and its callers, and not all that matters of them is known"
		}
		return c.placedAs(t, in) + ", which is not supported yet", a
	},
	secretOfStore: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		return c.on(t) + c.words.the(OfSecret, in.about.ID) + " comes from a secret store, which is not supported yet",
			advice{rule: "a secret comes from the environment until a store is supported",
				after: ": wherever it is used, the value is then read from the environment, and no longer from the store"}
	},
	secretNotDelivered: func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		a := advice{rule: `on a "docker-compose" target a secret is not delivered yet`, after: ", and set the secret in the service of the compose file"}
		if w.fixes[0].Class == Equal {
			a.after = ", since another item names the same"
		} else if lost := c.deliveredOn(in.about.ID); lost.Len() > 0 {
			a.after += "; it is then no longer delivered" + c.words.onTargets(lost) + " either"
		}
		return fmt.Sprintf(`%s%s uses %s, and a "docker-compose" target does not deliver secrets yet`, c.on(t), c.users(in), c.words.the(OfSecret, in.id)), a
	},
	accessLevel: tellAccess,
	httpTrigger: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		return c.on(t) + c.words.trigger(in.about.ID, in.index) + ` is an "http" trigger, which an "aws" target does not support yet`, advice{}
	},
	singletonEntry: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		return c.on(t) + c.words.the(OfEntry, in.about.ID) + ` is a "singleton", which an "aws" target does not support yet`, advice{}
	},
	volumeResource: unsupportedType,
	kvResource:     unsupportedType,
	cronTrigger: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		return c.on(t) + c.words.trigger(in.about.ID, in.index) + ` is a "cron" trigger, which is not supported yet`, advice{}
	},
	queueBatch: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		many := "several"
		if n := c.words.view.Value(in.at.pointer, strconv.Itoa(batchOf(*c.d.Entries[in.about.ID].Triggers[in.index].Queue))); n.Shown() {
			many = "up to " + n.String()
		}
		return fmt.Sprintf("%s%s takes %s messages at a time, and more than one is not supported yet", c.on(t), c.words.trigger(in.about.ID, in.index), many),
			advice{rule: "messages arrive one at a time", after: ": the trigger then takes one message at a time, on every target that has the entry"}
	},
	pythonApart:   providerCannot("Caravan cannot run as a process of its own yet"),
	providerApart: providerCannot("Caravan cannot run as a process of its own yet"),
	functionProvider: func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		return fmt.Sprintf("%s, and %s, whose SDK cannot run a wagon as a function", c.placedAs(t, in), c.provided(in)), c.inside(in, w)
	},
	providerWithoutSDK: providerCannot("has no SDK, and is not supported yet"),
	outsideCaller: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		a := advice{rule: "a wagon that is placed apart has only callers with its provider's code, until others are supported",
			after: "; where the other callers are meant to call it, there is no way yet"}
		return fmt.Sprintf("%s and is called from outside its provider's code, by %s, which is not supported yet", c.placedAs(t, in), c.outsideCallers(in.about.ID)), a
	},
	unreadInterface: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		return c.placedAs(t, in) + `, and nothing reads its "interface" yet`,
			advice{rule: `"interface" is for callers that do not have the provider's code`, after: ", which changes nothing today"}
	},
	functionCaller: func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		who, languages := c.speakers(in.callers)
		return fmt.Sprintf("%s and is called by %s, written in %s, whose SDK cannot call a function", c.placedAs(t, in), who, languages),
			advice{rule: "every caller of a wagon that is a function has an SDK that can call one", after: c.serviceMissing(t, in, w)}
	},
	callerWithoutSDK: func(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
		who, languages := c.speakers(in.callers)
		return fmt.Sprintf("%s and is called by %s, written in %s, for which there is no SDK; that is not supported yet", c.placedAs(t, in), who, languages),
			advice{rule: "a wagon that is placed apart has only callers in a language with an SDK, until others are supported"}
	},
	localEngine: tellLocalEngine,
	noEntry: func(c *check, t *TargetFacts, _ instance, _ ways) (string, advice) {
		return c.words.the(OfTarget, t.id) + ` has no entry, and an "aws" target needs one at least`,
			advice{rule: `without "entries" a target runs every entry`}
	},
	severalEngines: func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		name := nameOfType[definition.ResourceType(in.id)]
		a := advice{rule: fmt.Sprintf("all %s that one process uses have one engine; use the others from another entry", name),
			after: "; every entry of the target that uses what is changed then gets its other engine; or use them from different entries"}
		if len(w.fixes) == 0 {
			if w.splits {
				a.rule += "; to give some of them another engine would leave another process of the target with two"
			}
			if w.unpassed {
				a.rule += `; with the managed ones local, "creds_passthrough" would have nothing to pass credentials for`
			}
		}
		return fmt.Sprintf("%s%s uses %s of different engines, and one process can have only one for all its %s", c.on(t), c.users(in), name, name), a
	},
	resourceProperty: tellProperty,
	localState: func(c *check, t *TargetFacts, _ instance, _ ways) (string, advice) {
		return c.words.the(OfTarget, t.id) + ` states no "backend", and to keep its state in a local file is not supported yet`,
			advice{rule: `"backend" names the bucket that keeps the state of a target, and the table that locks it`,
				after: ": the state is then kept there, and everyone who can reach the bucket shares it"}
	},
}

// nameOfType names several resources of the types that have a setting for their engine.
var nameOfType = map[definition.ResourceType]string{definition.ResourceQueue: "queues", definition.ResourceBucket: "buckets"}

// on begins a message about something on a target.
func (c *check) on(t *TargetFacts) string { return "on " + c.words.the(OfTarget, t.id) + ", " }

// placedAs begins a message about where a wagon is placed.
func (c *check) placedAs(t *TargetFacts, in instance) string {
	return fmt.Sprintf("%s%s is placed %s", c.on(t), c.words.the(OfWagon, in.about.ID), quote(string(in.wagon)))
}

// users names the units of a target that have the code of the entry in the subject.
func (c *check) users(in instance) string {
	entry := c.words.the(OfEntry, in.about.ID)
	var sides []string
	for _, u := range in.units {
		if u.Kind == OfWagon && len(sides) < maxNamed {
			if t := c.words.view.Key(at("seams", u.ID)); t.Shown() {
				sides = append(sides, t.String())
			}
		}
	}
	held := len(in.units) > 0 && in.units[0].Kind == OfEntry
	count := len(in.units)
	if held {
		count--
	}
	if count == 0 {
		return entry
	}
	serving := "what serves " + several(OfWagon, sides, count)
	if held {
		return entry + ", and so " + serving + ","
	}
	return serving + ", with the code of " + entry + ","
}

// provided names the provider of a wagon with its language.
func (c *check) provided(in instance) string {
	provider := c.facts.wagons[in.about.ID].Provider.value
	_, languages := c.speakers([]string{provider})
	return fmt.Sprintf("its provider, %s, is written in %s", c.words.the(OfEntry, provider), languages)
}

// speakers names some entries, and the languages of those that it names.
func (c *check) speakers(ids []string) (who, languages string) {
	var shown, spoken []string
	for _, id := range ids {
		if len(shown) == maxNamed || !c.work.take(1) {
			break
		}
		fact := c.facts.entries[id].Language
		language, _ := fact.Get()
		// One that the files show is not a text of the definition.
		if t := c.words.view.Value(fact.Origin().Pointer, language); fact.Origin().Stated && !t.Shown() {
			language = ""
		}
		if language != "" && !slices.Contains(spoken, language) {
			spoken = append(spoken, language)
		}
		if t := c.words.view.Key(at("entries", id)); t.Shown() {
			shown = append(shown, t.String())
		}
	}
	languages = "another language"
	if len(spoken) > 0 {
		languages = list(spoken, "and")
	}
	return several(OfEntry, shown, len(ids)), languages
}

// providerCannot tells of a provider whose language does not let its wagon run apart.
func providerCannot(what string) telling {
	return func(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
		return fmt.Sprintf("%s, and %s, which %s", c.placedAs(t, in), c.provided(in), what), c.inside(in, w)
	}
}

// inside advises to run a wagon in the process of its callers, or says what that would need.
func (c *check) inside(in instance, w ways) advice {
	return advice{rule: c.toInside(in, w), after: ", which runs the wagon in the process of its callers"}
}

func (c *check) toInside(in instance, w ways) string {
	const needs = `"inproc", which runs the wagon in the process of its callers, needs each of them to have the provider's code`
	if w.inside == outsideCode {
		return needs + ", and the wagon is also called by " + c.outsideCallers(in.about.ID)
	}
	return needs
}

// serviceMissing says what a container for a wagon needs, where one is offered and it is not
// there. Each needs a compose file. What builds one on an "aws" target is not settled, and no rule
// asks for a service there.
func (c *check) serviceMissing(t *TargetFacts, in instance, w ways) string {
	switch contained := slices.ContainsFunc(w.fixes, func(f Fix) bool { return f.Edits[0].Value == string(definition.WagonContainer) }); {
	case !contained:
	case c.in.Compose == nil:
		return `; a "container" needs a compose file, and there is none`
	case t.runtime == definition.RuntimeDockerCompose && c.noService(c.facts.wagons[in.about.ID].Provider.value):
		return `; a "container" is built from the service of its provider in the compose file, which is not there`
	}
	return ""
}

// noService says whether the compose file has no service of an id. One that could not be read, or
// that includes another, does not show that.
func (c *check) noService(id string) bool {
	if c.compose == nil || c.compose.included {
		return false
	}
	_, there := c.compose.file.Service(id)
	return !there
}

func unsupportedType(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
	kind := c.words.valueAs("the type", in.at.pointer, string(c.facts.resources[in.id].Type), "a type")
	return fmt.Sprintf("%s%s is of %s, which is not supported yet", c.on(t), c.words.the(OfResource, in.id), kind), advice{}
}

// givenAlone says what an entry may do with a resource that it names alone.
func givenAlone(t definition.ResourceType) string {
	switch t {
	case definition.ResourceBucket:
		return ", which lets it read, write and delete"
	case definition.ResourceSearch:
		return ", which lets it read and write"
	case definition.ResourceQueue:
		return ", which lets it send"
	}
	return ""
}

// gainedAlone says what it may do then that it could not with "read".
var gainedAlone = map[definition.ResourceType]string{definition.ResourceBucket: "write and delete", definition.ResourceSearch: "write"}

func tellAccess(c *check, t *TargetFacts, in instance, w ways) (string, advice) {
	message := fmt.Sprintf("%s%s uses %s with %s, and access levels are not supported yet", c.on(t), c.users(in), c.words.the(OfResource, in.id),
		c.words.valueAs("the access", in.at.pointer, string(in.access), "an access"))
	kind := c.facts.resources[in.id].Type
	a := advice{rule: "a resource is named alone until access levels are supported"}
	switch {
	case len(w.fixes) == 0:
		a.rule = "nothing gives the same yet: named alone, the queue lets the entry send and not receive, and an entry receives from the queue of a trigger"
	case w.fixes[0].Class == Equal:
		a.after = ", which gives the same"
	case w.fixes[0].Class == Nearest:
		a.after = ", which also lets it " + gainedAlone[kind] + c.words.where(w.fixes[0], w.fixes[0].Effects.At(0))
	case w.fixes[0].Edits[0].Value != nil:
		a.after = givenAlone(kind)
	}
	return message, a
}

func tellLocalEngine(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
	by := "since nothing says otherwise"
	if in.from.Stated {
		switch in.from.Pointer {
		case at("targets", t.id, "default_composition"):
			by = `by its "default_composition"`
		case at("resources", in.id, "composition"):
			by = `by the "composition" of the resource`
		default:
			by = `by the "composition" of the target`
		}
	}
	message := fmt.Sprintf(`%s%s has a local engine, %s, and an "aws" target runs none`, c.on(t), c.words.the(OfResource, in.id), by)
	kind := c.facts.resources[in.id].Type
	if variant, ok := t.Variant(in.id).Get(); ok && localEngineOnly[kind] && variant != variants[kind][0] {
		message += "; " + quote(string(variant)) + " exists only as a local engine"
	}
	return message, advice{rule: `an "aws" target has every resource "cloud-managed"`, after: ", which has the target create a managed one"}
}

// withoutKey says what a resource is when a key is left out.
var withoutKey = map[string]string{
	"version":           "the version that the engine has by default",
	"extensions":        "no extension",
	"retention":         "the retention that the engine has by default",
	"max_message_bytes": "the limit that the engine has by default",
	"public_read":       "no public access",
}

func tellProperty(c *check, t *TargetFacts, in instance, _ ways) (string, advice) {
	if in.about.Part == "variant" {
		variant, _ := t.Variant(in.id).Get()
		after := ", which gives the resource another engine"
		if in.from.Pointer == at("resources", in.id, "variant") {
			after += ", on every target that does not state one itself"
		}
		return fmt.Sprintf("%s%s has %s, which is not supported yet", c.on(t), c.words.the(OfResource, in.id),
			c.words.valueAs("the variant", in.at.pointer, string(variant), "a variant")), advice{rule: "the variants that are supported are " + supportedVariants(), after: after}
	}
	composition, _ := t.Composition(in.id).Get()
	if m, _ := t.modeOf(composition); m == modeSupplied {
		return fmt.Sprintf("%s%s is not created by Caravan, which cannot apply %s to it", c.on(t), c.words.the(OfResource, in.id), quote(in.about.Part)),
			advice{rule: "what someone else creates has the properties that they give it", after: ", here and on every other target"}
	}
	return fmt.Sprintf("%s%s states %s, which is not supported yet", c.on(t), c.words.the(OfResource, in.id), quote(in.about.Part)),
		advice{rule: fmt.Sprintf("without %s a resource has %s", quote(in.about.Part), withoutKey[in.about.Part]),
			after: ": on every target where Caravan creates the resource, it then has " + withoutKey[in.about.Part]}
}

func supportedVariants() string {
	some := map[definition.ResourceType][]definition.Variant{}
	for t := range variants {
		some[t] = offered(t)
	}
	return byType(some)
}
