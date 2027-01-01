package composefile

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/load"
)

// Port is a container port that a service shows, or a range of them. The port of the
// host is not kept.
type Port struct {
	From, To int    // equal for a single port, and 0 unless Settled
	Protocol string // tcp, udp or sctp, and empty unless Settled
	Settled  bool   // the bytes state it, and no variable is in it
	Source   PortSource
	// Shared says that the text is not that of this place alone: it is an alias or has an
	// anchor, or is inside a value that has one, was reached through an alias or was
	// brought in by a merge key. No message, hint or pointer repeats such a text.
	Shared bool
	At     Place
}

// PortSource is the key a port stands under.
type PortSource int

const (
	FromPorts PortSource = iota
	FromExpose
)

// Ports returns the container ports of ports and then those of expose, each in the
// order of the file. One port may be there more than once.
func (s Service) Ports() []Port { return slices.Clone(s.fields().ports) }

// Shows says whether a settled port or range holds a number, whatever its protocol. A
// yes is final. A no is final only when PortsOpen returns false.
func (s Service) Shows(port int) bool {
	return slices.ContainsFunc(s.fields().ports, func(p Port) bool {
		return p.Settled && p.From <= port && port <= p.To
	})
}

// OnlyPort returns the one number that the settled ports come to, whatever the
// protocol, and false when they come to none or several. It is final only when
// PortsOpen returns false.
func (s Service) OnlyPort() (int, bool) {
	only := 0
	for _, p := range s.fields().ports {
		if !p.Settled {
			continue
		}
		if p.From != p.To || only != 0 && p.From != only {
			return 0, false
		}
		only = p.From
	}
	return only, only != 0
}

// PortsOpen says whether the service may have more container ports than the settled
// ones, with the reason and its place: a port that holds a variable, or another source.
func (s Service) PortsOpen() (Reason, Place, bool) {
	f := s.fields()
	for _, p := range f.ports {
		if !p.Settled {
			return ReasonVariable, p.At, true
		}
	}
	return s.OtherSource()
}

// ports reads the list of ports or that of expose.
func (r *reader) ports(p load.WrittenPart, source PortSource) []Port {
	var out []Port
	if kindOf(p) != load.WrittenList {
		r.report(wantsList, p.Place().Value)
		return nil
	}
	r.items(p, func(item load.WrittenPart) {
		var port Port
		var ok bool
		switch kind := kindOf(item); {
		case kind == load.WrittenMap && source == FromPorts:
			port, ok = r.longPort(item)
		case kind == load.WrittenInteger || kind == load.WrittenText:
			short := recall(r, &r.shortPorts[source], item, func(text string) shortPort {
				if kind == load.WrittenText {
					return readShort(text, source)
				}
				digits, plain := item.Integer()
				port, ok := containerPort(digits)
				return shortPort{port: port, wrong: badPort, ok: ok && plain}
			})
			if port, ok = short.port, short.ok; !ok {
				r.report(short.wrong, item.Place().Value)
			}
			port.At, port.Shared = item.Place(), item.Shared()
		default:
			r.report(badPort, item.Place().Value)
		}
		if ok {
			port.Source = source
			out = append(out, port)
		}
	})
	return out
}

// shortPort is what a port of the short form comes to.
type shortPort struct {
	port  Port
	ok    bool
	wrong problem // when it is not ok
}

// readShort reads [[ADDRESS:]HOST:]CONTAINER[/PROTOCOL]. The container's part follows the
// last colon that is not inside a variable: an address of the host and a default such
// as ${PORT:-8080} have colons of their own.
func readShort(s string, source PortSource) shortPort {
	host := ""
	if _, last := separators(s, ':'); last >= 0 {
		if source == FromExpose {
			return shortPort{wrong: badPort}
		}
		if !hostPart(s[:last]) {
			return shortPort{wrong: badHost}
		}
		host, s = s[:last], s[last+1:]
	}
	var port Port  // not settled where the container's part holds a variable
	var width Port // the ports of that part, settled even where its protocol is not
	switch holds(s) {
	case plainText:
		var ok bool
		if port, ok = containerPort(s); !ok {
			return shortPort{wrong: badPort}
		}
		width = port
	case hasVariable:
		// Where only the protocol holds one, no protocol makes wrong ports right.
		if slash, _ := separators(s, '/'); slash >= 0 && holds(s[:slash]) == plainText {
			var ok bool
			if width, ok = containerPort(s[:slash]); !ok {
				return shortPort{wrong: badPort}
			}
		}
	case notReadable:
		return shortPort{wrong: badPort}
	}
	if wrong, fits := rangesFit(host, width); !fits {
		return shortPort{wrong: wrong}
	}
	return shortPort{port: port, ok: true}
}

// rangesFit judges the host's part, which hostPart has passed, against the container's
// ports. It judges only where the port of the host holds no variable, whatever the
// address holds. A range of the host goes up. Where the container's part is settled as
// several ports and a port of the host is written, the host has as many. One container
// port takes a range of any width.
func rangesFit(host string, container Port) (problem, bool) {
	_, last := separators(host, ':')
	port := host[last+1:]
	if port == "" || holds(port) != plainText {
		return 0, true
	}
	from, to, isRange := strings.Cut(port, "-")
	if !isRange {
		to = from
	}
	low, _ := strconv.Atoi(from)
	high, _ := strconv.Atoi(to)
	switch {
	case low > high:
		return hostRangeDown, false
	case container.From != container.To && high-low != container.To-container.From:
		return unequalRanges, false
	}
	return 0, true
}

// hostPart says whether what stands before the container's part can be [ADDRESS:]HOST,
// where HOST is a port or a range of the host, or empty. It is not kept.
func hostPart(s string) bool {
	address, port, addressed := "", s, false
	if _, last := separators(s, ':'); last >= 0 {
		address, port, addressed = s[:last], s[last+1:], true
	}
	return hostPiece(port, "0123456789-", func() bool {
		from, to, isRange := strings.Cut(port, "-")
		return port == "" || hostPort(from) && (!isRange || hostPort(to))
	}) && (!addressed || hostPiece(address, "0123456789abcdefABCDEF.:[]", func() bool {
		if inside, ok := strings.CutPrefix(address, "["); ok {
			address, ok = strings.CutSuffix(inside, "]")
			if !ok {
				return false
			}
		}
		if address == "" {
			return true
		}
		// netip reads a zone, as in fe80::1%eth0, and Docker Compose does not.
		parsed, err := netip.ParseAddr(address)
		return err == nil && parsed.Zone() == ""
	}))
}

// hostPiece judges a piece of the host's part. Where it has a variable, only the
// characters around that can be judged. Without one, whole does.
func hostPiece(s, characters string, whole func() bool) bool {
	switch holds(s) {
	case plainText:
		return whole()
	case notReadable:
		return false
	}
	from := 0
	for _, p := range pieces(s) {
		if strings.Trim(s[from:p.from], characters) != "" {
			return false
		}
		from = p.to
	}
	return strings.Trim(s[from:], characters) == ""
}

// hostPort says whether a text is a port of the host, of which 0 is any free one.
func hostPort(s string) bool {
	_, err := strconv.ParseUint(s, 10, 16)
	return err == nil
}

// containerPort reads a port or a range, with or without a protocol.
func containerPort(s string) (Port, bool) {
	s, protocol, _ := strings.Cut(s, "/")
	protocol, known := protocolOf(protocol)
	from, to, isRange := strings.Cut(s, "-")
	if !isRange {
		to = from
	}
	first, ok1 := decimal(from)
	last, ok2 := decimal(to)
	if !known || !ok1 || !ok2 || first < 1 || last > 65535 || first > last {
		return Port{}, false
	}
	return Port{From: first, To: last, Protocol: protocol, Settled: true}, true
}

func protocolOf(s string) (string, bool) {
	if s == "" {
		return "tcp", true
	}
	if len(s) > len("sctp") {
		return "", false
	}
	s = strings.ToLower(s)
	return s, s == "tcp" || s == "udp" || s == "sctp"
}

// longPort reads a port written as a map, of which target is the container's.
func (r *reader) longPort(p load.WrittenPart) (Port, bool) {
	var target Number
	var protocol Scalar
	var within holding // what the protocol holds
	wrong := len(r.found)
	r.members(p, func(m load.WrittenMember) {
		switch m.Name {
		case "target":
			r.field(m, func(p load.WrittenPart) { target = r.number(p, badPort) })
		case "protocol":
			r.field(m, func(p load.WrittenPart) { protocol, within = r.text(p), r.holds(p) })
		}
	}, nil)
	if len(r.found) > wrong || r.stopped {
		return Port{}, false
	}
	if !target.Stated {
		r.report(noTarget, p.Place().Value)
		return Port{}, false
	}
	shared := target.Shared || protocol.Shared
	port := Port{At: target.At, Shared: shared}
	if target.Settled {
		if port, _ = containerPort(strconv.Itoa(target.Value)); !port.Settled {
			r.report(badPort, target.At.Value)
			return Port{}, false
		}
		port.At, port.Shared = target.At, shared
	}
	switch within {
	case hasVariable:
		return Port{At: target.At, Shared: shared}, true
	case plainText:
		if name, known := protocolOf(protocol.Text); known {
			if port.Settled {
				port.Protocol = name
			}
			return port, true
		}
	}
	r.report(badPort, protocol.At.Value)
	return Port{}, false
}

// decimal reads a number of plain digits, without a zero before another digit. This is
// stricter than Docker Compose, which reads the port "080" as 80: a zero in front makes
// a number octal to some readers, and a number that two readers could take differently
// is refused.
func decimal(s string) (int, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" || len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 32)
	return int(n), err == nil
}
