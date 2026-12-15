package rust

import (
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// place is where a marker stands.
type place uint8

const (
	listedPlace     place = iota // on a trait, or an include_interface!, directly in a module
	notOnTraitPlace              // on another item, or an inner attribute of a module
	inBlockPlace                 // in a function, an impl, a trait body, a type or an expression
	inMacroPlace                 // in a macro's body
)

// form is how a marker's path is spelled.
type form uint8

const (
	bare      form = iota // wagon
	qualified             // caravan_rpc::wagon
	absolute              // ::caravan_rpc::wagon
	local                 // self::wagon, super::…::wagon, crate::…::wagon
)

// ref is a recognizable spelling of a marker: its form and its last name.
type ref struct {
	form form
	name string
}

// classify returns the spelling of p when it names the marker name in a form
// the rules recognize. A path rooted at another crate, or at caravan_rpc
// through more than one segment, is not a marker.
func classify(p path, name string) (ref, bool) {
	if p.last != name {
		return ref{}, false
	}
	switch {
	case p.segs == 1 && !p.abs:
		return ref{bare, name}, true
	case p.segs == 2 && p.first == crateName && p.abs:
		return ref{absolute, name}, true
	case p.segs == 2 && p.first == crateName:
		return ref{qualified, name}, true
	case p.segs > 1 && p.local && !p.abs:
		return ref{local, name}, true
	}
	return ref{}, false
}

// marker is one marker: #[wagon…], possibly inside cfg_attr, or an
// include_interface! invocation.
type marker struct {
	at    int // the offset of the attribute's '#', or of the macro's path
	ref   ref
	macro bool // include_interface!
	args  int  // the index of the bracket holding the arguments, or -1
	bad   int  // the offset of a shape after the path the SDK does not accept, or -1
}

// group is the markers of one item, or of one attribute run in a block or a
// macro body, and where they stand. trait is the trait's name for a listed
// attribute group.
type group struct {
	mod     int
	place   place
	trait   string
	markers []marker
}

// group records the markers ms of one item; an item with none adds nothing.
func (r *reader) group(mod int, pl place, trait string, ms []marker) {
	if len(ms) > 0 {
		r.groups = append(r.groups, group{mod, pl, trait, ms})
	}
}

// readAttribute returns the markers in one attribute, in text order: the
// attribute itself, or each attribute of a cfg_attr, nested to any depth,
// without evaluating a predicate. A marker inside cfg_attr stands at the '#'
// of the whole attribute.
func (r *reader) readAttribute(a attr) []marker {
	var out []marker
	stack := []span{{a.from, a.to}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		p, ok := r.path(s.from, s.to)
		if !ok {
			continue
		}
		e := p.end
		args := e < s.to && r.isOpen(e, '(') && r.toks[e].pair == s.to-1
		if p.segs == 1 && !p.abs && p.first == "cfg_attr" {
			if args {
				parts := r.split(e+1, s.to-1)
				for k := len(parts) - 1; k >= 1; k-- {
					stack = append(stack, parts[k])
				}
			}
			continue
		}
		ref, ok := classify(p, wagonName)
		if !ok {
			continue
		}
		m := marker{at: a.at, ref: ref, args: -1, bad: -1}
		switch {
		case args:
			m.args = e
		case e < s.to:
			m.bad = r.toks[e].start
		}
		out = append(out, m)
	}
	return out
}

// facts are what a marker states: the name it registers (empty when only the
// description names it), its description, and its role.
type facts struct {
	name string
	desc *string
	role source.Role
}

func (f facts) same(g facts) bool {
	if f.name != g.name || f.role != g.role || (f.desc == nil) != (g.desc == nil) {
		return false
	}
	return f.desc == nil || *f.desc == *g.desc
}

// fault is an argument fault: its code's rank in the code table and its
// finding, given the marker's position.
type fault struct {
	rank  int
	build func(source.Position) diag.Diagnostic
}

// The ranks of the argument codes, in the code table's order.
const (
	rankMalformed = iota
	rankNotLiteral
)

// faults keeps, of the faults added in text order, the first of the lowest
// rank.
type faults struct{ best *fault }

func (fs *faults) add(rank int, build func(source.Position) diag.Diagnostic) {
	if fs.best == nil || rank < fs.best.rank {
		fs.best = &fault{rank, build}
	}
}

func badForm(at source.Position) diag.Diagnostic { return source.BadForm(at) }

// declare decides a listed group: the first argument fault of its markers,
// in the code table's order and then in the text's; else a conflict when
// they state different facts; else one declaration with every marker.
func (r *reader) declare(g group) (*source.Declaration, *diag.Diagnostic) {
	var fs faults
	var at int
	var all []facts
	for _, m := range g.markers {
		before := fs.best
		var f facts
		if m.macro {
			f = r.includeArgs(m, &fs)
		} else {
			f = r.wagonArgs(m, g.trait, &fs)
		}
		if fs.best != before {
			at = m.at
		}
		all = append(all, f)
	}
	if fs.best != nil {
		d := fs.best.build(r.lines.At(at))
		return nil, &d
	}
	first := r.lines.At(g.markers[0].at)
	for _, f := range all[1:] {
		if !f.same(all[0]) {
			d := source.Conflict(first, g.trait)
			return nil, &d
		}
	}
	d := &source.Declaration{Role: all[0].role, Name: all[0].name, Unnamed: g.markers[0].macro, Description: all[0].desc}
	for _, m := range g.markers {
		d.Markers = append(d.Markers, r.lines.At(m.at))
	}
	return d, nil
}

// wagonArgs reads the arguments of #[wagon(…)]: description = "…" and
// name = "…", each at most once, a trailing comma allowed. The retired local
// and identity, in any form, an unknown argument, a repeat and a shape the SDK
// does not parse are malformed; a value that is not a string literal is not
// a literal.
func (r *reader) wagonArgs(m marker, trait string, fs *faults) facts {
	f := facts{name: trait, role: source.Declares}
	if m.bad >= 0 {
		fs.add(rankMalformed, badForm)
		return f
	}
	if m.args < 0 || m.args+1 == r.toks[m.args].pair {
		return f
	}
	seen := map[string]bool{}
	for _, a := range r.arguments(m.args+1, r.toks[m.args].pair) {
		if a.from == a.to || r.toks[a.from].kind != word {
			fs.add(rankMalformed, badForm)
			continue
		}
		key := r.spelled(a.from)
		switch key {
		case "local", "identity":
			fs.add(rankMalformed, func(at source.Position) diag.Diagnostic { return source.Retired(at, key) })
			continue
		case "description", "name":
		default:
			fs.add(rankMalformed, func(at source.Position) diag.Diagnostic { return source.UnknownArgument(at, key) })
			continue
		}
		if seen[key] {
			fs.add(rankMalformed, func(at source.Position) diag.Diagnostic { return source.Repeated(at, key) })
			continue
		}
		seen[key] = true
		if a.to-a.from < 3 || !r.isPunct(a.from+1, '=') {
			fs.add(rankMalformed, badForm)
			continue
		}
		v, rd := r.stringValue(a.from+2, a.to)
		if !literalFault(rd, key, fs) {
			if key == "name" {
				f.name = v
			} else {
				f.desc = &v
			}
		}
	}
	return f
}

// includeArgs reads the arguments of include_interface!: a string literal,
// then optionally caller, a trailing comma allowed.
func (r *reader) includeArgs(m marker, fs *faults) facts {
	f := facts{role: source.Declares}
	g := r.toks[m.args]
	if m.args+1 == g.pair {
		fs.add(rankMalformed, badForm)
		return f
	}
	for n, a := range r.arguments(m.args+1, g.pair) {
		switch {
		case a.from == a.to:
			fs.add(rankMalformed, badForm)
		case n == 0:
			v, rd := r.stringValue(a.from, a.to)
			if !literalFault(rd, "description", fs) {
				f.desc = &v
			}
		case n == 1 && a.to-a.from == 1 && r.isWord(a.from, "caller"):
			f.role = source.Calls
		default:
			fs.add(rankMalformed, badForm)
		}
	}
	return f
}

// literalFault adds the fault of a value read as rd, if it has one, and
// reports whether it did.
func literalFault(rd reading, key string, fs *faults) bool {
	switch rd {
	case notLiteral:
		fs.add(rankNotLiteral, func(at source.Position) diag.Diagnostic { return source.NotLiteral(at, key) })
	case badEscape:
		fs.add(rankNotLiteral, func(at source.Position) diag.Diagnostic { return source.BadEscape(at, key) })
	default:
		return false
	}
	return true
}
