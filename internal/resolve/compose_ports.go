package resolve

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/bits"
	"slices"
	"strconv"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// portState is what is wrong with the port of an "http" trigger.
type portState int

const (
	portUndecided portState = iota // something open in the service leaves it undecided
	portSeveral                    // the trigger states none, and the service has several
	portLacking                    // the service has ports, and not the one stated
	portNone                       // the service has none
)

// portVerdict is what is wrong with the port of an "http" trigger.
type portVerdict struct {
	trigger int
	state   portState
	service *servicePorts // one for all triggers of the entry
}

// servicePorts is what a service shows of its container ports. It is made once for a
// service, and answers for each trigger without a look at every port.
type servicePorts struct {
	open         composefile.Reason // why there may be more ports, or ReasonNone when there are not
	has, several bool               // of the settled ones, by their numbers
	// own are the numbers written in one place alone, and shared those that are also
	// text of another place.
	own, shared portSet
	// sayable are the numbers that a hint may name. There are none when they are too
	// many. withheld says that the service has others besides, or can have.
	sayable  []int
	withheld bool
}

// portSet holds numbers as ranges, which are sorted and do not meet.
type portSet []portRange

type portRange struct{ from, to int }

// setOf makes a set of ranges in any order, and uses their slice for it.
func setOf(ranges []portRange) portSet {
	slices.SortFunc(ranges, func(a, b portRange) int { return cmp.Compare(a.from, b.from) })
	out := ranges[:0]
	for _, r := range ranges {
		if last := len(out) - 1; last >= 0 && r.from <= out[last].to+1 {
			out[last].to = max(out[last].to, r.to)
			continue
		}
		out = append(out, r)
	}
	return out
}

func (s portSet) holds(n int) bool {
	_, found := slices.BinarySearchFunc(s, n, func(r portRange, n int) int {
		switch {
		case r.to < n:
			return -1
		case r.from > n:
			return 1
		}
		return 0
	})
	return found
}

func (s portSet) count() int {
	n := 0
	for _, r := range s {
		n += r.to - r.from + 1
	}
	return n
}

// workOfPorts is how many steps it takes to judge some triggers by a number of ports:
// the ports are sorted once, and each trigger is a search among them.
func workOfPorts(ports, triggers int) int {
	return (ports + triggers) * (1 + bits.Len(uint(ports)))
}

func portsShown(service composefile.Service) *servicePorts {
	s := &servicePorts{}
	if source, _, other := service.OtherSource(); other {
		s.open = source
	}
	first := 0
	for p := range service.EachPort() {
		if !p.Settled {
			s.open = composefile.ReasonVariable
			continue
		}
		s.several = s.several || p.From != p.To || s.has && p.From != first
		s.has, first = true, p.From
		if p.Shared {
			s.shared = append(s.shared, portRange{p.From, p.To})
		} else {
			s.own = append(s.own, portRange{p.From, p.To})
		}
	}
	s.own, s.shared = setOf(s.own), setOf(s.shared)
	many := s.own.count() > maxListed
	s.withheld = many || len(s.shared) > 0 || s.open != composefile.ReasonNone
	if many {
		return s
	}
	for _, r := range s.own {
		for n := r.from; n <= r.to; n++ {
			if !s.shared.holds(n) {
				s.sayable = append(s.sayable, n)
			}
		}
	}
	return s
}

func (s *servicePorts) holds(n int) bool { return s.own.holds(n) || s.shared.holds(n) }

// httpTriggers returns how many of some triggers are "http" ones.
func httpTriggers(triggers []definition.Trigger) int {
	n := 0
	for _, t := range triggers {
		if t.HTTP != nil {
			n++
		}
	}
	return n
}

// portsOf judges the port of each "http" trigger: it is one the service has, and
// where none is stated the service has one alone. Of two ports it is certain that they
// are not one, whatever else the service may have.
func portsOf(triggers []definition.Trigger, service composefile.Service) []portVerdict {
	shown := portsShown(service)
	open := shown.open != composefile.ReasonNone
	var out []portVerdict
	for i, t := range triggers {
		if t.HTTP == nil {
			continue
		}
		v := portVerdict{trigger: i, service: shown}
		switch stated := t.HTTP.Port; {
		case stated != nil && shown.holds(*stated), stated == nil && shown.has && !shown.several && !open:
			continue
		case open && (stated != nil || !shown.several):
			v.state = portUndecided
		case stated == nil && shown.several:
			v.state = portSeveral
		case shown.has:
			v.state = portLacking
		default:
			v.state = portNone
		}
		out = append(out, v)
	}
	return out
}

// portsOpenFor says why a service may have more ports than the file settles.
var portsOpenFor = map[composefile.Reason]string{
	composefile.ReasonVariable: "a port of the service holds a variable",
	composefile.ReasonExtends:  `the service has "extends", which can bring in more ports`,
	composefile.ReasonInclude:  "the file includes another, which could give the service more ports",
}

// port raises a finding about the port of an "http" trigger.
func (c *check) port(t *TargetFacts, entry string, v portVerdict) {
	pointer := item(at("entries", entry, "triggers"), v.trigger) + "/http"
	stated := c.d.Entries[entry].Triggers[v.trigger].HTTP.Port
	p := value(pointer)
	about := Subject{Kind: OfTrigger, ID: entry, Part: "http"}
	what := c.words.trigger(entry, v.trigger) + " states no port"
	if stated != nil {
		p = value(pointer + "/port")
		what = c.words.trigger(entry, v.trigger) + " listens on " +
			c.words.portOr(p.pointer, strconv.Itoa(*stated))
	}
	a := advice{rule: `"port" is a container port that the service has under "ports" or "expose", and can be left out where the service has one alone`}
	if v.state == portUndecided {
		why := portsOpenFor[v.service.open]
		c.raise(diag.ComposeUndecided, t.id, about, p,
			fmt.Sprintf("%s, and the compose file does not settle whether that is right: %s", what, why), a)
		return
	}
	for _, n := range v.service.sayable {
		a.fixes = append(a.fixes, settingValue(pointer+"/port", json.Number(strconv.Itoa(n))))
	}
	has := "the service has none"
	switch v.state {
	case portSeveral:
		// Another port in the compose file would not say which one is meant.
		has = "the service has several"
		if v.service.withheld {
			a.fixes = append(a.fixes, choosingPort(pointer+"/port", v.service)...)
		}
	case portLacking:
		has = "the service does not have it"
		fallthrough
	default:
		act := "add the port that the trigger states to \"expose\" of the service, in the compose file"
		if stated == nil {
			act = "state the port the code listens on under \"expose\" of the service, in the compose file"
		}
		service, _ := c.compose.file.Service(entry)
		if a = c.inCompose(a, exposing(service, stated), act); a.remedy != nil {
			a.after = ", or " + act
		}
	}
	c.raise(diag.ComposePort, t.id, about, p,
		fmt.Sprintf(`%s, and %s in the compose file; Caravan reads "ports" and "expose" there, and not the Dockerfile`, what, has), a)
}

// choosingPort is the fix that writes a port of the author's choice, for the ports of
// the service that a hint does not name. It is one of those the file shows, unless a
// variable or another source leaves open which there are.
func choosingPort(pointer string, service *servicePorts) []Fix {
	if service.open != composefile.ReasonNone {
		from := Choice{What: "the port the code listens on", Told: `state "port" as the port the code listens on`}
		if len(service.sayable) > 0 {
			from.Told = "state it as the port the code listens on, where that is another"
		}
		return choosing(pointer, from, leadsOf.Port...)
	}
	from := Choice{What: "the one of the service's ports that the code listens on"}
	from.Told = `state "port" as ` + from.What
	if len(service.sayable) > 0 {
		from.Told = "state it as another of the service's ports, where the code listens on that one"
	}
	return choosing(pointer, from)
}

// exposing is the change to the compose file that gives a service the port a trigger
// states, or else one that the author chooses.
func exposing(service composefile.Service, stated *int) []edit.Edit {
	to := serviceEdits{name: service.Name(), service: service}
	if !service.Part("expose").List {
		to.set("expose", []any{})
	}
	add := edit.Edit{Action: edit.Add, Pointer: inService(service.Name(), "expose"), Choose: true}
	if stated != nil {
		add = add.With(json.Number(strconv.Itoa(*stated)))
	}
	return append(to.edits, add)
}

// portOr names a port that a trigger states.
func (w words) portOr(pointer, number string) string {
	if t := w.view.Value(pointer, number); t.Shown() {
		return "the port " + t.String()
	}
	return "a port"
}
