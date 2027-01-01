package resolve

import (
	"fmt"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// targetRules are the rules about one target. Each runs for each selected target,
// names it, and is otherwise as the rules of the definition are.
var targetRules = []func(*check, *TargetFacts){
	placementsOfEntries,
	placementsOfWagons,
	compositionOfTarget,
	callersInProcess,
	passthrough,
	region,
	languagesOfServing,
	composeRequired,
	namesOfPeers,
}

// placed judges one placement: it is of something the definition has, and one that
// the kind of the target has. Of those, only the ones in offers are advised, with the leads
// of placing it in another way.
func placed[P ~string](c *check, t *TargetFacts, kind Kind, id string, exists bool, stated map[string]P, legal []P, offers func() []P, leads []Lead) {
	n := nouns[kind]
	pointer := at("targets", t.id, n.section, id)
	placement := stated[id]
	about := Subject{Kind: kind, ID: id, Part: "placement"}
	if !exists {
		c.unknownKey(t, kind, id, pointer, placement, unstated(stated))
		return
	}
	if slices.Contains(legal, placement) {
		return
	}
	runtime := at("targets", t.id, "runtime")
	fixes := setting(pointer, offers(), leads...)
	if kind == OfWagon {
		fixes = reaching(c.ofWagon(id), fixes)
	}
	a := advice{rule: fmt.Sprintf("a %s target places %s as %s", quote(string(t.runtime)), n.a, list(legal, "or")), fixes: fixes}
	if kind == OfWagon && len(fixes) == 0 {
		a.rule += ", and none of them can be used here yet: " + c.toInside(instance{about: about}, ways{inside: c.obstacleOf(id)})
	}
	c.raise(diag.DefinitionPlacementNotLegal, t.id, about, value(pointer),
		fmt.Sprintf("%s places %s as %s, which a target of %s does not have", c.words.the(OfTarget, t.id), c.words.the(kind, id),
			c.words.valueOr(pointer, string(placement), "something"), c.words.valueAs("the kind", runtime, string(t.runtime), "its kind")),
		a)
}

// unknownKey refuses a key of a target that names nothing of the definition. The
// ids it can have instead are those that the target does not state yet.
func (c *check) unknownKey(t *TargetFacts, kind Kind, id, pointer string, stated any, free func(string) bool) {
	n := nouns[kind]
	var ids []string
	var leads []Lead
	switch kind {
	case OfEntry:
		ids, leads = c.facts.entryIDs, leadsOf.EntryRenamed
	case OfWagon:
		ids, leads = c.facts.wagonIDs, leadsOf.WagonRenamed
	case OfResource:
		ids, leads = c.facts.resourceIDs, leadsOf.ResourceRenamed
	}
	a := advice{rule: "a key here is the id of " + n.a}
	if len(ids) <= maxListed {
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !free(id) })
		a.fixes = renaming(pointer, ids, treeOf(stated), leads...)
		for i, id := range ids {
			switch kind {
			case OfEntry:
				a.fixes[i].Reaches = Reach{Wagons: listOf(c.wagonsNamed(id)...)}
			case OfWagon:
				a.fixes[i].Reaches = c.ofWagon(id)
			case OfResource:
				a.fixes[i].Reaches = c.ofEngines(c.facts.resources[id].Type)
			}
		}
	}
	if leads = nil; kind == OfEntry {
		leads = leadsOf.EntryRemoved
	}
	a.fixes = append(a.fixes, removing(pointer, leads...)...)
	c.raise(diag.DefinitionUnknownReference, t.id, Subject{Kind: kind, ID: id}, key(pointer),
		fmt.Sprintf("%s has a setting for %s, which is not %s", c.words.the(OfTarget, t.id), c.words.keyOr(pointer, "a name"), n.a), a)
}

// placementsOfEntries: a target places entries of the definition, where its kind can.
// Each kind has both places that an entry can be given, so placing one in another way
// has no leads.
func placementsOfEntries(c *check, t *TargetFacts) {
	stated := c.d.Targets[t.id].Entries
	if !c.work.take(1 + len(stated)) {
		return
	}
	for id := range stated {
		_, exists := c.facts.entries[id]
		legal := placements[t.runtime].entries
		placed(c, t, OfEntry, id, exists, stated, legal, func() []definition.EntryPlacement { return filtered(legal, runsEntry) }, nil)
	}
}

// placementsOfWagons: a target places wagons of the definition, where its kind can.
func placementsOfWagons(c *check, t *TargetFacts) {
	stated := c.d.Targets[t.id].Seams
	if !c.work.take(1 + len(stated)) {
		return
	}
	for id := range stated {
		_, exists := c.facts.wagons[id]
		legal := placements[t.runtime].wagons
		placed(c, t, OfWagon, id, exists, stated, legal, func() []definition.WagonPlacement {
			return filtered(legal, func(p definition.WagonPlacement) bool {
				if p == definition.WagonInProcess {
					return c.obstacleOf(id) == noObstacle
				}
				return !c.support.refusesWagon(t, id, p)
			})
		}, leadsOf.WagonPlacement)
	}
}

// filtered returns the items of a list that are of use.
func filtered[T any](all []T, use func(T) bool) []T {
	return slices.DeleteFunc(slices.Clone(all), func(one T) bool { return !use(one) })
}

// compositionOfTarget: a target overrides resources of the definition, with an
// engine of their type that can act there.
func compositionOfTarget(c *check, t *TargetFacts) {
	stated := c.d.Targets[t.id].Composition
	if !c.work.take(1 + len(stated)) {
		return
	}
	for id := range stated {
		pointer := at("targets", t.id, "composition", id)
		r, exists := c.facts.resources[id]
		if !exists {
			c.unknownKey(t, OfResource, id, pointer, stated[id], unstated(stated))
			continue
		}
		o := t.overrides[id]
		if o.variant == "" {
			continue
		}
		place := pointer + "/variant"
		// Taking out the only member would leave a map that the format refuses.
		removed := place
		if o.composition == "" {
			removed = pointer
		}
		about := Subject{Kind: OfResource, ID: id, Part: "variant"}
		variant := c.words.valueAs("the variant", place, string(o.variant), "a variant")
		switch {
		case !variantLegal(r.Type, o.variant):
			a := c.variantAdvice(r.Type, place, removed, leadsOf.OverrideVariant)
			// Another engine would do no good where none can act.
			if len(variants[r.Type]) == 0 || t.withoutEffect(id) {
				a.fixes = removing(removed)
			}
			c.raise(diag.DefinitionVariantNotLegal, t.id, about, value(place),
				fmt.Sprintf("%s gives %s %s, which a resource of %s does not have", c.words.the(OfTarget, t.id), c.words.the(OfResource, id),
					variant, c.typeOf(id, r.Type)), a)
		case t.withoutEffect(id):
			c.raise(diag.DefinitionVariantNotLegal, t.id, about, value(place),
				fmt.Sprintf("%s gives %s %s, which cannot act, since the resource is managed there", c.words.the(OfTarget, t.id), c.words.the(OfResource, id), variant),
				advice{rule: `the variant of a queue or a bucket names its local engine, and a managed one has none`, fixes: removing(removed)})
		}
	}
}

// callersInProcess: a wagon that runs in its callers is called only by entries that
// have its provider's code. It is judged by the callers the wagon declares, whichever
// of them are on the target.
func callersInProcess(c *check, t *TargetFacts) {
	for _, id := range c.facts.across {
		if !c.work.take(1) {
			return
		}
		if placement, ok := t.WagonPlacement(id).Get(); !ok || placement != definition.WagonInProcess {
			continue
		}
		p := c.callersPart(id)
		c.raise(diag.DefinitionCallerOutsideCodeSet, t.id, Subject{Kind: OfWagon, ID: id, Part: "callers"}, p,
			fmt.Sprintf("on %s, %s runs in the process of its callers, but is called from outside its provider's code, by %s",
				c.words.the(OfTarget, t.id), c.words.the(OfWagon, id), c.outsideCallers(id)),
			advice{rule: `a wagon can run in the process of its callers only where each of them has the provider's code, which is to have the same "path"`,
				fixes: []Fix{c.fewerCallers(id, ProvidersCode)},
				after: "; the other way, to place the wagon apart, is not supported yet for a caller with other code"})
	}
}

// passthrough: credentials are passed to local containers that use something
// managed.
func passthrough(c *check, t *TargetFacts) {
	if !t.passthrough || !c.work.take(1+len(t.overrides)) {
		return
	}
	pointer := at("targets", t.id, "creds_passthrough")
	message := `%s states "creds_passthrough", and no resource is managed on it`
	switch {
	case t.runtime != definition.RuntimeDockerCompose:
		message = `%s states "creds_passthrough", and runs no local container to pass credentials to`
	case t.managed() > 0:
		return
	}
	c.raise(diag.DefinitionPassthroughInvalid, t.id, Subject{Kind: OfTarget, ID: t.id, Part: "creds_passthrough"}, value(pointer),
		fmt.Sprintf(message, c.words.the(OfTarget, t.id)),
		advice{rule: `"creds_passthrough" passes your cloud credentials to local containers, for the resources that are "cloud-managed" on a "docker-compose" target`,
			fixes: removing(pointer)})
}

// region: a target that creates something at the cloud provider states where.
func region(c *check, t *TargetFacts) {
	from := t.Region().Origin()
	if !c.work.take(1) || from.Stated {
		return
	}
	var why string
	switch {
	case t.runtime == definition.RuntimeAWS:
		why = `it runs at the cloud provider`
	case t.passthrough:
		why = `it states "creds_passthrough"`
	case t.backend.origin.Stated:
		why = `it states a "backend"`
	default:
		return
	}
	p := value(at("targets", t.id))
	c.raise(diag.DefinitionRegionRequired, t.id, Subject{Kind: OfTarget, ID: t.id, Part: "region"}, p,
		fmt.Sprintf(`%s states no "region", and needs one: %s`, c.words.the(OfTarget, t.id), why),
		advice{rule: `"region" is required on an "aws" target, and on a "docker-compose" target with "creds_passthrough" or a "backend"`,
			fixes: choosing(from.Pointer, Choice{What: "the region of the cloud provider", Examples: listOf("eu-west-1")})})
}

// unstated tells the keys that a map does not have.
func unstated[V any](stated map[string]V) func(string) bool {
	return func(id string) bool { _, ok := stated[id]; return !ok }
}
