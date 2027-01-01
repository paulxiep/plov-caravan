package resolve

import (
	"maps"
	"slices"

	"github.com/paulxiep/caravan/definition"
)

// Resolved is what one target gets: the processes that run there, the settings and the
// access of each, and what they use. Lists are in a fixed order, so that equal definitions
// give equal bytes.
type Resolved struct {
	Target     string             `json:"target"`
	Kind       definition.Runtime `json:"kind"`
	Units      []Unit             `json:"units"`
	Resources  []UnitResource     `json:"resources"`
	Seams      []UnitSeam         `json:"seams"`
	Secrets    []UnitSecret       `json:"secrets"`
	Deliveries []Delivery         `json:"deliveries"`
}

// UnitKind says where a unit comes from.
type UnitKind string

const (
	// UnitEntry is an entry of the definition.
	UnitEntry UnitKind = "entry"
	// UnitServingSide is a process that Caravan derives to serve one wagon.
	UnitServingSide UnitKind = "serving-side"
)

// Unit is one process of a target.
type Unit struct {
	Name string   `json:"name"`
	Kind UnitKind `json:"kind"`
	// Seam is the wagon that a serving side serves.
	Seam      string `json:"seam,omitempty"`
	Placement string `json:"placement"`
	// CodeSet is the cleaned path of the code, or nil for the code of an entry that
	// states none. Two that are nil are never the same code for that.
	CodeSet *string `json:"codeSet"`
	// Role is "serve:<wagon>" for a serving side, and empty for an entry.
	Role     string    `json:"role"`
	Settings []Setting `json:"settings"` // by name, and then by what they deliver
	Grants   []Grant   `json:"grants"`
}

// Setting is one setting of a unit.
type Setting struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
	From   Source `json:"from"`

	// value is what the setting holds, where resolution knows it, and constant says that it
	// is a fixed credential of a local engine. of tells what the setting delivers. None of
	// them is published.
	value    *string
	constant bool
	of       delivered
}

// Source is where the value of a setting comes from. Exactly one member is set.
type Source struct {
	// Output is "<resource>.<detail>".
	Output  string          `json:"output,omitempty"`
	Literal *string         `json:"literal,omitempty"`
	Peers   map[string]Peer `json:"peers,omitempty"`
	// Secret is the key under "secrets".
	Secret string `json:"secret,omitempty"`
	// Caller says that whoever runs the target supplies the value.
	Caller bool `json:"caller,omitempty"`
}

// Peer is how a unit reaches a wagon that it calls. Mode is "inproc", "http" or "function".
type Peer struct {
	Mode    string `json:"mode"`
	Address string `json:"address,omitempty"` // the name of a unit
}

// Grant is what a unit may do with a resource.
type Grant struct {
	Resource string            `json:"resource"`
	Access   definition.Access `json:"access"`
}

// UnitResource is a resource as the target provides it.
type UnitResource struct {
	Name string                  `json:"name"`
	Type definition.ResourceType `json:"type"`
	// Variant is the engine in effect.
	Variant     string                 `json:"variant"`
	Composition definition.Composition `json:"composition"`
	Properties  map[string]string      `json:"properties"`
}

// UnitSeam is a wagon on the target. Callers are the declared ones that are on it.
type UnitSeam struct {
	Interface string   `json:"interface"`
	Provider  string   `json:"provider"`
	Placement string   `json:"placement"`
	Callers   []string `json:"callers"`
}

// UnitSecret is a secret, with the units that read it.
type UnitSecret struct {
	Name    string   `json:"name"`
	From    string   `json:"from"`
	ID      string   `json:"id,omitempty"`
	Readers []string `json:"readers"`
}

// Delivery is a queue that a unit is called for.
type Delivery struct {
	Queue string `json:"queue"`
	Unit  string `json:"unit"`
	Batch int    `json:"batch"`
	By    string `json:"by"` // "target" or "caller"
}

// delivered is what a setting delivers. Two settings of one name are one when it is equal,
// and else they meet, however alike their sources look.
type delivered struct {
	kind   deliveredKind
	id     string // of the resource, or of the secret
	detail string // of the resource, or the type of a selector
}

type deliveredKind uint8

const (
	ofDetail deliveredKind = iota + 1
	ofSecret
	ofSelector
	ofPeers
	ofTargetRegion
	ofCallerRegion
	ofEngineRegion
)

// lack is something that a target would need and that Caravan has no way to provide. No
// result is built for a target that has one.
type lack struct {
	about Subject
	what  lackKind
}

type lackKind uint8

const (
	lacksLocalEngine lackKind = iota + 1 // a local engine on a target that has none
	lacksType                            // a type of resource that no target provides
	lacksEngine                          // an engine that no target provides
	lacksOneSelector                     // a unit that would need two values of one selector
	lacksServingUnit                     // a wagon whose provider serves it and is not there
)

// Resolved returns what a target gets, and false where that cannot be used: the target was
// not selected, it or the definition has an error, or something it needs has no way to be
// provided. What is returned is the caller's own, and nothing changes it afterwards.
func (r Result) Resolved(target string) (Resolved, bool) {
	built, ok := r.built[target]
	if !ok || r.refused[""] || r.refused[target] {
		return Resolved{}, false
	}
	return built.copy(), true
}

// Sole is Resolved for a call that selected one target, whichever it was.
func (r Result) Sole() (Resolved, bool) {
	if len(r.built) == 1 {
		for id := range r.built {
			return r.Resolved(id)
		}
	}
	return Resolved{}, false
}

// Shown returns what the setting holds, where that is known and the setting is no secret.
// Whether it is one is said by its name's entry in the table of settings, and never read from
// the value: a local engine's user can equal its password.
func (s Setting) Shown() (string, bool) {
	if s.Secret || s.value == nil {
		return "", false
	}
	return *s.value, true
}

// copy returns a result that shares nothing with this one that can be written to.
func (r *Resolved) copy() Resolved {
	out := *r
	out.Units = slices.Clone(r.Units)
	for i := range out.Units {
		u := &out.Units[i]
		u.CodeSet, u.Settings, u.Grants = copyOf(u.CodeSet), slices.Clone(u.Settings), slices.Clone(u.Grants)
		for j := range u.Settings {
			s := &u.Settings[j]
			s.From.Literal, s.From.Peers, s.value = copyOf(s.From.Literal), maps.Clone(s.From.Peers), copyOf(s.value)
		}
	}
	out.Resources = slices.Clone(r.Resources)
	for i := range out.Resources {
		out.Resources[i].Properties = maps.Clone(out.Resources[i].Properties)
	}
	out.Seams = slices.Clone(r.Seams)
	for i := range out.Seams {
		out.Seams[i].Callers = slices.Clone(out.Seams[i].Callers)
	}
	out.Secrets = slices.Clone(r.Secrets)
	for i := range out.Secrets {
		out.Secrets[i].Readers = slices.Clone(out.Secrets[i].Readers)
	}
	out.Deliveries = slices.Clone(r.Deliveries)
	return out
}

func copyOf(s *string) *string {
	if s == nil {
		return nil
	}
	return new(*s)
}
