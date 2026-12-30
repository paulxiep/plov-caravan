package fate

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/structure"
)

// text is a text at a place, given as in a row.
type text struct{ place, value string }

// accepts says whether the schema of the format takes a text at a place. It asks the
// schema about a small definition that holds the text there, so that no form is written
// down a second time.
func (f *file) accepts(place, value string) bool {
	known, ok := f.accepted[text{place, value}]
	if !ok {
		if f.accepted == nil {
			f.accepted, f.probes = map[text]bool{}, map[string]*probe{}
		}
		if f.probes[place] == nil {
			f.probes[place] = probeAt(place)
		}
		f.work.take(workOfFinding)
		known = f.probes[place].takes(value)
		f.accepted[text{place, value}] = known
	}
	return known
}

// probe is a small definition with one place in it to write into. What else it lacks does
// not matter. A file can have very many texts to ask about, so one probe serves all of a
// place.
type probe struct {
	definition, holder map[string]any
	key, pointer       string
}

func probeAt(place string) *probe {
	keys := strings.Split(place, "/")[1:]
	for i, key := range keys {
		if key == "*" {
			keys[i] = sample[keys[i-1]]
		}
	}
	definition, last := map[string]any{}, len(keys)-1
	holder := definition
	for _, key := range keys[:last] {
		inner := map[string]any{}
		holder[key] = inner
		holder = inner
	}
	return &probe{definition, holder, keys[last], at(keys...)}
}

func (p *probe) takes(value string) bool {
	schema, err := structure.Definition()
	if err != nil {
		return false
	}
	p.holder[p.key] = value
	return !slices.ContainsFunc(schema.Check(p.definition), func(f structure.Failure) bool { return f.Pointer == p.pointer })
}

func accepts(place, value string) bool { return probeAt(place).takes(value) }

// sample has a name of the right form for each map of names that a new key can be below.
var sample = map[string]string{"entries": "a", "seams": "A", "resources": "a", "secrets": "a", "targets": "a", "composition": "a"}
