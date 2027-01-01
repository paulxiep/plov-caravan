package composefile

import (
	"iter"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/load"
)

// ServiceCount returns how many services the file has.
func (f *File) ServiceCount() int { return len(f.services) }

// PortCount returns how many ports EachPort gives. A range is one.
func (s Service) PortCount() int { return len(s.fields().ports) }

// EachPort gives the container ports of ports and then those of expose, each in the
// order of the file, without a copy of them all. One port may be there more than once.
func (s Service) EachPort() iter.Seq[Port] { return slices.Values(s.fields().ports) }

// Part is what is written at a place of the file, for one who would change it there. The
// zero Part is one that is absent.
type Part struct {
	There     bool // the key is there, also when it has no value or is reset
	Map, List bool // the kind of its value, and neither for any other
	// Reset says that it is written with the tag !reset, which takes away what is written.
	// It is neither a map nor a list here, and all else takes what is written for absent. A
	// merge key can still bring in a value for it, which all else reads.
	Reset bool
	// Shared says that the value is not that of this place alone, by the same rule as
	// Port.Shared. A change of it, or inside it, changes another place as well.
	Shared bool
}

func partOf(p load.WrittenPart) Part {
	kind := kindOf(p)
	return Part{There: true, Map: kind == load.WrittenMap, List: kind == load.WrittenList, Shared: p.Shared()}
}

// partNames are the parts of a service that are kept: the service itself, and those that
// say how many run and which ports it has.
var partNames = [...]string{"", "deploy", "deploy.mode", "deploy.replicas", "scale", "expose", "ports"}

// keep keeps what is written at a part, when it is one of those above. Where the same key
// is written there with !reset, that is what a change would meet, and it stays.
func (s *service) keep(name string, p load.WrittenPart) {
	if i := slices.Index(partNames[:], name); i >= 0 && !s.parts[i].Reset {
		s.parts[i] = partOf(p)
	}
}

// gone keeps that a part is written with !reset.
func (s *service) gone(name string, was Part) {
	if i := slices.Index(partNames[:], name); i >= 0 {
		s.parts[i] = was
	}
}

// Part returns what is written at a part of the service: at "" the service itself, and
// else at deploy, deploy.mode, deploy.replicas, scale, expose or ports. Any other is
// absent.
func (s Service) Part(name string) Part {
	if i := slices.Index(partNames[:], name); i >= 0 {
		return s.fields().parts[i]
	}
	return Part{}
}

// ServicesPart returns what is written at services.
func (f *File) ServicesPart() Part { return f.all }

// PartAt returns the part that a change at a JSON Pointer writes: the one there, or else
// the nearest around it that is there. A service that is reset is found here, and nothing
// inside a part that is reset. Of a service it knows the parts that Service.Part knows,
// and takes any other for absent.
func (f *File) PartAt(pointer string) Part {
	tokens := strings.Split(pointer, "/")[1:]
	if len(tokens) == 0 || tokens[0] != "services" || !f.all.There {
		return f.root
	}
	if len(tokens) == 1 || f.all.Reset {
		return f.all
	}
	name := strings.NewReplacer("~1", "/", "~0", "~").Replace(tokens[1])
	if reset, ok := f.reset[name]; ok {
		return reset
	}
	service, ok := f.Service(name)
	if !ok {
		return f.all
	}
	at := service.Part("")
	for i := range tokens[2:] {
		inside := service.Part(strings.Join(tokens[2:3+i], "."))
		if at.Reset || !inside.There {
			break
		}
		at = inside
	}
	return at
}
