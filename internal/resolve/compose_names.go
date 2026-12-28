package resolve

import (
	"fmt"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// localEngines are the services a Compose target adds for local resources, by the
// engine. One serves all resources of its engine.
var localEngines = map[definition.Variant]string{
	definition.VariantPostgres:     "postgres",
	definition.VariantRedis:        "redis",
	definition.VariantRedisStreams: "redis",
	definition.VariantRabbitMQ:     "rabbitmq",
	definition.VariantMinIO:        "minio",
	definition.VariantOpenSearch:   "opensearch",
}

// engine returns the first resource that the target adds an engine of a name for.
func (c *check) engine(t *TargetFacts, name string) (string, bool) {
	possible := false
	for _, n := range localEngines {
		possible = possible || n == name
	}
	if !possible || !c.work.take(len(c.facts.resourceIDs)) {
		return "", false
	}
	for _, id := range c.facts.resourceIDs {
		composition, _ := t.Composition(id).Get()
		variant, ok := t.Variant(id).Get()
		if ok && composition == definition.CompositionLocal && localEngines[variant] == name {
			return id, true
		}
	}
	return "", false
}

// namesOfPeers: a service that a target adds for a wagon has a name of its own.
// Two such services, or one and an engine, are seen without the compose file.
func namesOfPeers(c *check, t *TargetFacts) {
	if !c.work.take(1 + len(t.wagons)) {
		return
	}
	taken := map[string]string{} // the wagons before, by the name of their service
	for _, wagon := range t.peers() {
		fact := c.facts.wagons[wagon].ServiceName
		name, ok := fact.Get()
		if !ok {
			continue
		}
		p := value(at("seams", wagon))
		called := "the service made for it"
		if from := fact.Origin(); from.Stated {
			p = value(from.Pointer)
		}
		if t := c.words.view.Key(at("seams", wagon)); t.Shown() && c.words.view.Value(p.pointer, name).Shown() {
			called += ", " + quote(name) + ","
		}
		declared, included := false, false
		if c.compose != nil {
			_, declared = c.compose.file.Service(name)
			included = c.compose.included
		}
		other, twice := taken[name]
		if !twice {
			taken[name] = wagon
		}
		var with string
		if declared {
			with = "a service of the compose file"
		} else if twice {
			with = "the one made for " + c.words.the(OfWagon, other)
		} else if resource, ok := c.engine(t, name); ok {
			with = "the local engine of " + c.words.the(OfResource, resource)
		}
		about := Subject{Kind: OfWagon, ID: wagon, Part: "service_name"}
		message := fmt.Sprintf("on %s, %s is a container, and %s ", c.words.the(OfTarget, t.id), c.words.the(OfWagon, wagon), called)
		a := advice{rule: `the service of a wagon has a name that no other service of the target has: "service_name", or else the wagon's name in lowercase, with "-" between its words`}
		switch {
		case with != "":
			a.fixes = reaching(c.ofWagon(wagon), choosing(at("seams", wagon, "service_name"), Choice{What: "a name that no other service has"}, leadsOf.OtherServiceName...))
			c.raise(diag.DefinitionNameCollision, t.id, about, p, message+"has the name of "+with, a)
		case included:
			c.raise(diag.ComposeUndecided, t.id, about, p,
				message+"could have the name of one in the files that the compose file includes, which Caravan does not read", a)
		}
	}
}
