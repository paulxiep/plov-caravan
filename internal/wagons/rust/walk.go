package rust

import (
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// context is what a run of tokens is: the direct items of a module, a block
// (a function, an impl, a trait body, a type, an expression), or the body of
// a macro.
type context uint8

const (
	inModule context = iota
	inBlock
	inMacro
)

// scope is a run of tokens [from, to) to walk, and the module it is in.
type scope struct {
	from, to int
	ctx      context
	mod      int
}

// span is a run of tokens [from, to).
type span struct{ from, to int }

// reader walks one file's tokens. The walk keeps its pending scopes on a
// stack, so nesting never recurses.
type reader struct {
	data []byte
	toks []token
	mods []*module
	// includeMacro is the offset of the file's first macro_rules!
	// include_interface, or -1.
	includeMacro int
	groups       []group
	// renames are the warnings for imports that rename the marker or the crate.
	renames []diag.Diagnostic
	work    []scope
	lines   *source.Lines
}

// walk visits every token of the file once, from the file's own module down.
func (r *reader) walk() {
	r.mods = append(r.mods, newModule())
	r.work = append(r.work, scope{0, len(r.toks), inModule, 0})
	for len(r.work) > 0 {
		s := r.work[len(r.work)-1]
		r.work = r.work[:len(r.work)-1]
		switch s.ctx {
		case inModule:
			r.module(s)
		case inBlock:
			r.loose(s, inBlockPlace)
		case inMacro:
			r.loose(s, inMacroPlace)
		}
	}
}

func (r *reader) push(s scope) { r.work = append(r.work, s) }

// interior pushes the inside of the bracket at i as a scope of ctx and
// returns the index after its closing bracket.
func (r *reader) interior(i int, ctx context, mod int) int {
	r.push(scope{i + 1, r.toks[i].pair, ctx, mod})
	return r.toks[i].pair + 1
}

// module walks the direct items of a module.
func (r *reader) module(s scope) {
	i := s.from
	for i < s.to {
		var outer []marker
		for {
			a, ok := r.attribute(i, s.to)
			if !ok {
				break
			}
			ms := r.readAttribute(a)
			if a.inner {
				r.group(s.mod, notOnTraitPlace, "", ms)
			} else {
				outer = append(outer, ms...)
			}
			i = a.next
		}
		i = r.item(i, s, outer)
	}
}

// item reads the item at i, after its outer attributes, whose markers are
// outer, and returns the index after it.
func (r *reader) item(i int, s scope, outer []marker) int {
	if i >= s.to {
		r.group(s.mod, notOnTraitPlace, "", outer)
		return s.to
	}
	k := r.visibility(i, s.to)
	if r.isWord(k, "trait") && k+1 < s.to && r.toks[k+1].kind == word {
		r.group(s.mod, listedPlace, r.name(k+1), outer)
		return r.rest(k, s)
	}
	r.group(s.mod, notOnTraitPlace, "", outer)
	switch {
	case r.isWord(k, "use"):
		return r.use(r.toks[i].start, k+1, s.to, s.mod)
	case r.isWord(k, "mod"):
		return r.mod(i, k, s)
	case r.isWord(k, "unsafe") && r.isWord(k+1, "mod"):
		return r.mod(i, k+1, s)
	case r.isWord(k, "extern") && r.isWord(k+1, "crate"):
		return r.externCrate(i, k+2, s)
	case r.isWord(k, "macro"):
		return r.declMacro(k, s)
	}
	if next, ok := r.macroRules(k, s, true); ok {
		return next
	}
	if next, ok := r.invocation(k, s, listedPlace); ok {
		if next < s.to && r.isPunct(next, ';') {
			next++
		}
		return next
	}
	return r.rest(k, s)
}

// visibility returns the index after pub, pub(…) or nothing at i.
func (r *reader) visibility(i, to int) int {
	if !r.isWord(i, "pub") {
		return i
	}
	i++
	if i < to && r.isOpen(i, '(') {
		i = r.toks[i].pair + 1
	}
	return i
}

// rest walks an item that is not a module, a use, an extern crate or a
// macro, from k, as a block, and returns the index after it: after its first
// semicolon, or after its first braces unless it is a const, static or type
// item, which ends at its semicolon.
func (r *reader) rest(k int, s scope) int {
	semicolon := r.isWord(k, "static") || r.isWord(k, "type") ||
		r.isWord(k, "const") && !(r.isWord(k+1, "fn") || r.isWord(k+1, "unsafe") ||
			r.isWord(k+1, "async") || r.isWord(k+1, "extern"))
	j := k
	for j < s.to {
		if r.isPunct(j, ';') {
			j++
			break
		}
		if r.toks[j].kind == open {
			brace := r.isOpen(j, '{')
			j = r.toks[j].pair + 1
			if brace && !semicolon {
				break
			}
			continue
		}
		j++
	}
	r.push(scope{k, j, inBlock, s.mod})
	return j
}

// mod reads "mod NAME { … }" or "mod NAME;" with the keyword at k, in the
// item at i. A module named caravan_rpc binds the crate's name.
func (r *reader) mod(i, k int, s scope) int {
	if k+1 >= s.to || r.toks[k+1].kind != word {
		return r.rest(k, s)
	}
	if r.name(k+1) == crateName {
		r.mods[s.mod].bindCrate(r.toks[i].start)
	}
	switch {
	case k+2 < s.to && r.isOpen(k+2, '{'):
		r.mods = append(r.mods, newModule())
		return r.interior(k+2, inModule, len(r.mods)-1)
	case k+2 < s.to && r.isPunct(k+2, ';'):
		return k + 3
	}
	return r.rest(k, s)
}

// externCrate reads "extern crate NAME [as ALIAS];" from the name at k, in
// the item at i.
func (r *reader) externCrate(i, k int, s scope) int {
	if k >= s.to || r.toks[k].kind != word {
		return r.rest(i, s)
	}
	crate, bound := r.name(k), r.name(k)
	j := k + 1
	alias := false
	if r.isWord(j, "as") && j+1 < s.to && r.toks[j+1].kind == word {
		bound, alias = r.name(j+1), true
		j += 2
	}
	at := r.toks[i].start
	switch {
	case crate == crateName && alias && bound != crateName && bound != "_":
		r.renames = append(r.renames, source.PackageRenamed(r.lines.At(at), bound))
	case crate != crateName && bound == crateName:
		r.mods[s.mod].bindCrate(at)
	}
	for j < s.to && !r.isPunct(j, ';') {
		j++
	}
	return min(j+1, s.to)
}

// declMacro reads "macro NAME (…) { … }" or "macro NAME { … }" with the
// keyword at k: its brackets are macro bodies.
func (r *reader) declMacro(k int, s scope) int {
	j := k + 1
	for j < s.to && r.toks[j].kind != open {
		j++
	}
	for j < s.to && r.toks[j].kind == open {
		brace := r.isOpen(j, '{')
		j = r.interior(j, inMacro, s.mod)
		if brace {
			break
		}
	}
	return j
}

// macroRules reads "macro_rules! NAME { … }" at k; its body is a macro body.
// A definition named include_interface in a module or a block is recorded.
func (r *reader) macroRules(k int, s scope, record bool) (int, bool) {
	if !(r.isWord(k, "macro_rules") && k+3 < s.to && r.isPunct(k+1, '!') &&
		r.toks[k+2].kind == word && r.toks[k+3].kind == open) {
		return 0, false
	}
	if record && r.name(k+2) == includeName {
		r.includeMacro = earliest(r.includeMacro, r.toks[k].start)
	}
	j := r.interior(k+3, inMacro, s.mod)
	if j < s.to && r.isPunct(j, ';') {
		j++
	}
	return j, true
}

// invocation reads a macro invocation "PATH!(…)" at k.
func (r *reader) invocation(k int, s scope, pl place) (int, bool) {
	p, ok := r.path(k, s.to)
	if !ok {
		return 0, false
	}
	return r.invoked(k, p, s, pl)
}

// invoked reads the rest of a macro invocation whose path p starts at k. An
// invocation of the SDK's include_interface is a marker whose place is pl;
// any other invocation's body is a macro body. It returns the index after
// the invocation's brackets.
func (r *reader) invoked(k int, p path, s scope, pl place) (int, bool) {
	if p.end+1 >= s.to || !r.isPunct(p.end, '!') || r.toks[p.end+1].kind != open {
		return 0, false
	}
	g := p.end + 1
	if ref, ok := classify(p, includeName); ok {
		r.group(s.mod, pl, "", []marker{{at: r.toks[k].start, ref: ref, macro: true, args: g, bad: -1}})
		return r.toks[g].pair + 1, true
	}
	return r.interior(g, inMacro, s.mod), true
}

// loose walks a block or a macro body: every attribute run and every
// invocation of include_interface in it is a marker in place pl, and every
// bracket inside is walked the same way, a macro invocation's as a macro
// body.
func (r *reader) loose(s scope, pl place) {
	i := s.from
	for i < s.to {
		if a, ok := r.attribute(i, s.to); ok {
			var ms []marker
			for ok {
				ms = append(ms, r.readAttribute(a)...)
				i = a.next
				a, ok = r.attribute(i, s.to)
			}
			r.group(s.mod, pl, "", ms)
			continue
		}
		t := r.toks[i]
		switch {
		case t.kind == open:
			i = r.interior(i, s.ctx, s.mod)
			continue
		case r.isWord(i, "use"):
			i = r.use(t.start, i+1, s.to, -1)
			continue
		case r.isWord(i, "macro") && i+1 < s.to && r.toks[i+1].kind == word:
			i = r.declMacro(i, s)
			continue
		}
		if next, ok := r.macroRules(i, s, s.ctx == inBlock); ok {
			i = next
			continue
		}
		if t.kind != word && !r.colons(i, s.to) || i > s.from && r.isPunct(i-1, '$') && r.toks[i-1].end == t.start {
			i++
			continue
		}
		// A path is read once, whatever follows it: what follows an incomplete
		// one, a::<T> or a macro's a::$b, is the next step's.
		k := i
		p, ok := r.path(i, s.to)
		i = p.end
		if ok {
			if next, invoked := r.invoked(k, p, s, pl); invoked {
				i = next
			}
		}
	}
}

// attr is one attribute: its content [from, to) inside the brackets, the
// offset of its '#', whether it is inner (#![…]), and the index after it.
type attr struct {
	from, to int
	at       int
	inner    bool
	next     int
}

// attribute reads "#[…]" or "#![…]" at i.
func (r *reader) attribute(i, to int) (attr, bool) {
	if i >= to || !r.isPunct(i, '#') {
		return attr{}, false
	}
	j := i + 1
	inner := j < to && r.isPunct(j, '!')
	if inner {
		j++
	}
	if j >= to || !r.isOpen(j, '[') {
		return attr{}, false
	}
	pair := r.toks[j].pair
	return attr{from: j + 1, to: pair, at: r.toks[i].start, inner: inner, next: pair + 1}, true
}

// path is a path "[::]a::b::c" read from tokens.
type path struct {
	abs         bool // starts with ::
	segs        int
	first, last string
	local       bool // starts with self, super or crate
	end         int  // the index after the path
}

// path reads the path at i: an optional leading ::, then identifiers joined
// by ::. It reports false when they do not end in an identifier; end is
// then the index of the token where reading stopped.
func (r *reader) path(i, to int) (path, bool) {
	p := path{}
	if r.colons(i, to) {
		p.abs = true
		i += 2
	}
	for i < to && r.toks[i].kind == word {
		n := r.name(i)
		if p.segs == 0 {
			p.first = n
			p.local = !r.toks[i].raw && (n == "self" || n == "super" || n == "crate")
		}
		p.last = n
		p.segs++
		i++
		if !r.colons(i, to) {
			p.end = i
			return p, true
		}
		i += 2
	}
	p.end = i
	return p, false
}

// split cuts the tokens [from, to) at their top-level commas. It returns at
// least one span; a span may be empty.
func (r *reader) split(from, to int) []span {
	var out []span
	start := from
	for i := from; i < to; {
		switch {
		case r.toks[i].kind == open:
			i = r.toks[i].pair + 1
		case r.isPunct(i, ','):
			out = append(out, span{start, i})
			i++
			start = i
		default:
			i++
		}
	}
	return append(out, span{start, to})
}

// arguments splits the tokens [from, to) into arguments; one trailing comma
// is allowed and makes no argument.
func (r *reader) arguments(from, to int) []span {
	parts := r.split(from, to)
	if n := len(parts); n > 1 && parts[n-1].from == parts[n-1].to {
		parts = parts[:n-1]
	}
	return parts
}

// name returns the identifier at i without r#.
func (r *reader) name(i int) string {
	t := r.toks[i]
	if t.raw {
		return string(r.data[t.start+2 : t.end])
	}
	return string(r.data[t.start:t.end])
}

// spelled returns the identifier at i as written.
func (r *reader) spelled(i int) string {
	return string(r.data[r.toks[i].start:r.toks[i].end])
}

// isWord reports whether the token at i is the keyword w: not raw.
func (r *reader) isWord(i int, w string) bool {
	if i < 0 || i >= len(r.toks) {
		return false
	}
	t := r.toks[i]
	return t.kind == word && !t.raw && t.end-t.start == len(w) && string(r.data[t.start:t.end]) == w
}

func (r *reader) isPunct(i int, c byte) bool {
	return i >= 0 && i < len(r.toks) && r.toks[i].kind == punct && r.data[r.toks[i].start] == c
}

func (r *reader) isOpen(i int, c byte) bool {
	return i >= 0 && i < len(r.toks) && r.toks[i].kind == open && r.data[r.toks[i].start] == c
}

// colons reports whether the tokens at i and i+1, before to, are "::" with
// nothing between.
func (r *reader) colons(i, to int) bool {
	return i+1 < to && r.isPunct(i, ':') && r.isPunct(i+1, ':') && r.toks[i].end == r.toks[i+1].start
}
