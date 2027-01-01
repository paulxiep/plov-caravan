package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/definition"
)

// binding is what ties an entry to a resource: an item of "uses", a queue trigger, or
// both. There is one for a resource, however many of them name it.
type binding struct {
	resource string
	// access is the union of what they ask for, sorted. It is empty for a type that takes
	// no access.
	access []definition.Access
}

// ties are what an entry is tied to. They are read from the definition, and so are the same on
// every target.
type ties struct {
	resources []binding // by resource
	secrets   []string  // sorted
	messages  []messages
	// unsettled says that an item or a trigger names nothing that it can be for, so that
	// the entry could be tied to something else besides. unclear says that what it may do
	// with a resource, or how many messages it takes at a time, is not settled.
	unsettled, unclear bool
}

// messages is a queue that calls an entry, with how many it takes at a time.
type messages struct {
	queue string
	batch int
}

// accessAlone is the access of a resource that "uses" names alone. Another type has none.
var accessAlone = map[definition.ResourceType]definition.Access{
	definition.ResourceQueue:  definition.AccessProducer,
	definition.ResourceBucket: definition.AccessReadWrite,
	definition.ResourceSearch: definition.AccessReadWrite,
	definition.ResourceVolume: definition.AccessMount,
}

// tiesOf returns what an entry is tied to.
func tiesOf(d *definition.Definition, e definition.Entry) ties {
	var b ties
	access := map[string][]definition.Access{}
	secrets := map[string]bool{}
	for _, u := range e.Uses {
		id := usedID(u)
		r, isResource := d.Resources[id]
		_, isSecret := d.Secrets[id]
		switch {
		case isResource == isSecret: // neither, or one id for two things
			b.unsettled = true
		case isSecret:
			secrets[id] = true
			b.unclear = b.unclear || u.Grant != nil
		case u.Grant == nil:
			access[id] = append(access[id], accessAlone[r.Type])
		case slices.Contains(accesses[r.Type], u.Grant.Access):
			access[id] = append(access[id], u.Grant.Access)
		default:
			access[id] = append(access[id], "")
			b.unclear = true
		}
	}
	batches := map[string]int{}
	for _, t := range e.Triggers {
		if t.Queue == nil {
			continue
		}
		id := t.Queue.From
		if d.Resources[id].Type != definition.ResourceQueue {
			b.unsettled = true
			continue
		}
		batch := batchOf(*t.Queue)
		if before, twice := batches[id]; twice {
			b.unclear = b.unclear || before != batch
			continue
		}
		batches[id] = batch
		access[id] = append(access[id], definition.AccessConsumer)
	}
	for _, id := range sortedKeys(access) {
		b.resources = append(b.resources, binding{id, unionOf(access[id])})
	}
	for _, id := range sortedKeys(batches) {
		b.messages = append(b.messages, messages{id, batches[id]})
	}
	b.secrets = sortedKeys(secrets)
	return b
}

// unionOf puts accesses together. Reading and writing takes in reading.
func unionOf(all []definition.Access) []definition.Access {
	both := slices.Contains(all, definition.AccessReadWrite)
	all = slices.DeleteFunc(all, func(a definition.Access) bool { return a == "" || both && a == definition.AccessRead })
	slices.Sort(all)
	return slices.Compact(all)
}

// grantsOf returns what a unit may do with the resources that it is tied to. Only what
// Caravan creates at the cloud provider asks who comes: a local engine does not, and one
// that whoever runs the target supplies is theirs to open.
func (p *plan) grantsOf(b ties) []Grant {
	out := []Grant{}
	for _, one := range b.resources {
		if p.provided[one.resource].mode != modeProvisioned {
			continue
		}
		for _, access := range one.access {
			out = append(out, Grant{one.resource, access})
		}
	}
	return out
}
