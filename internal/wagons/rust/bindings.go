package rust

import "github.com/paulxiep/caravan/internal/wagons/source"

// The names the rules know.
const (
	crateName   = "caravan_rpc"
	wagonName   = "wagon"
	includeName = "include_interface"
)

// module holds what the bindings of one module say about a marker's identity:
// only use and extern crate items directly in the module, and a module named
// caravan_rpc. It keeps the first offset of each, not every binding, so
// deciding a marker reads no list.
type module struct {
	// bare are the explicit use bindings of wagon and include_interface.
	bare map[string]*imported
	// globs are the glob imports of the SDK. Another glob prevents nothing: a
	// name two globs both bring in does not compile.
	globs imported
	// crate is the offset of the first binding of caravan_rpc other than the
	// crate itself, or -1: a module, a use or an extern crate … as caravan_rpc.
	crate int
}

// imported is what a module's imports of one name are: whether one is the
// SDK's own, whether one of those is spelled without a leading ::, and the
// offset of the first that is not the SDK's, or -1.
type imported struct {
	sdk, relative bool
	foreign       int
}

func (n *imported) add(at int, sdk, abs bool) {
	if !sdk {
		n.foreign = earliest(n.foreign, at)
		return
	}
	n.sdk = true
	n.relative = n.relative || !abs
}

func newModule() *module {
	return &module{
		bare:  map[string]*imported{wagonName: {foreign: -1}, includeName: {foreign: -1}},
		globs: imported{foreign: -1},
		crate: -1,
	}
}

func (m *module) bindCrate(at int) { m.crate = earliest(m.crate, at) }

// prefix is what a use tree has read of a path so far.
type prefix struct {
	abs         bool
	segs        int
	first, last string
}

func (p *prefix) add(name string) {
	if p.segs == 0 {
		p.first = name
	}
	p.last = name
	p.segs++
}

// useFrame is one tree list of a use item being read: the prefix its trees
// share and the index of the token that ends it.
type useFrame struct {
	pre prefix
	end int
}

// use reads the use item whose statement starts at offset at and whose tree
// starts at the token from, and returns the index after its semicolon. The
// tree ends at the first token a use tree cannot hold, so a use with no
// semicolon takes nothing after it. With mod at or above 0 its bindings go to
// that module; below 0 only its renames are reported. Nested groups are read
// on a stack.
func (r *reader) use(at, from, to, mod int) int {
	end := from
	for end < to {
		if r.isOpen(end, '{') {
			end = r.toks[end].pair + 1
			continue
		}
		if r.toks[end].kind != word && !r.isPunct(end, ':') && !r.isPunct(end, '*') &&
			!r.isPunct(end, ',') && !r.isPunct(end, '$') {
			break
		}
		end++
	}
	stack := []useFrame{{end: end}}
	i := from
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		if i >= f.end {
			stack = stack[:len(stack)-1]
			i = f.end + 1
			continue
		}
		p := f.pre
		if p.segs == 0 && r.colons(i, f.end) {
			p.abs = true
			i += 2
		}
		fresh, descended := true, false
	tree:
		for i < f.end {
			t := r.toks[i]
			switch {
			case t.kind == word:
				if n := r.name(i); !(fresh && p.segs > 0 && n == "self" && !t.raw) {
					p.add(n)
				}
				fresh = false
				i++
				if r.colons(i, f.end) {
					i += 2
					continue
				}
				if r.isWord(i, "as") && i+1 < f.end && r.toks[i+1].kind == word {
					r.bind(at, p, false, r.name(i+1), true, mod)
					i += 2
				} else {
					r.bind(at, p, false, "", false, mod)
				}
				break tree
			case r.isPunct(i, '*'):
				r.bind(at, p, true, "", false, mod)
				i++
				break tree
			case r.isOpen(i, '{'):
				stack = append(stack, useFrame{pre: p, end: t.pair})
				i++
				descended = true
				break tree
			default:
				break tree
			}
		}
		if descended {
			continue
		}
		for i < f.end && !r.isPunct(i, ',') {
			if r.toks[i].kind == open {
				i = r.toks[i].pair
			}
			i++
		}
		if i < f.end {
			i++
		}
	}
	if end < to && r.isPunct(end, ';') {
		return end + 1
	}
	return end
}

// bind records one leaf of a use tree: the path p, a glob, or a name bound
// as alias. A rename of the SDK's marker or crate is warned at the item.
func (r *reader) bind(at int, p prefix, glob bool, alias string, hasAlias bool, mod int) {
	if p.segs == 0 {
		return
	}
	crate := p.first == crateName
	if glob {
		if mod >= 0 && crate && p.segs == 1 {
			m := r.mods[mod]
			m.globs.add(at, true, p.abs)
		}
		return
	}
	name := p.last
	if hasAlias {
		name = alias
	}
	marker := crate && p.segs == 2 && (p.last == wagonName || p.last == includeName)
	switch {
	case name == "_":
		return
	case marker && name != p.last:
		r.renames = append(r.renames, source.MarkerRenamed(r.lines.At(at), name))
		return
	case crate && p.segs == 1 && name != crateName:
		r.renames = append(r.renames, source.PackageRenamed(r.lines.At(at), name))
		return
	case mod < 0:
		return
	}
	m := r.mods[mod]
	switch name {
	case wagonName, includeName:
		m.bare[name].add(at, marker, p.abs)
	case crateName:
		if !(crate && p.segs == 1) {
			m.bindCrate(at)
		}
	}
}

// identity decides whether a marker spelled ref, in module mod, is the SDK's.
// When it is not, it returns the root name the warning is about and the
// offset of the binding that prevents it, or -1 when nothing binds it.
func (r *reader) identity(mod int, ref ref) (ok bool, root string, prevent int) {
	m := r.mods[mod]
	switch ref.form {
	case absolute:
		return true, "", -1
	case qualified:
		return m.crate < 0, crateName, m.crate
	case local:
		return false, ref.name, -1
	}
	n := *m.bare[ref.name]
	prevent = n.foreign
	if ref.name == includeName {
		prevent = earliest(prevent, r.includeMacro)
	}
	if !n.sdk {
		n = m.globs
	}
	switch {
	case prevent >= 0 || !n.sdk:
		return false, ref.name, prevent
	case n.relative && m.crate >= 0:
		return false, crateName, m.crate
	}
	return true, "", -1
}

// earliest returns the smaller offset, where -1 is none.
func earliest(a, b int) int {
	if a < 0 || b >= 0 && b < a {
		return b
	}
	return a
}
