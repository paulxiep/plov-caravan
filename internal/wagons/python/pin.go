package python

import "github.com/paulxiep/caravan/internal/wagons/source"

// pinName is the attribute that marks a generated caller.
const pinName = "__caravan_pin__"

// pin decides whether a marked class is a generated caller. The generator
// writes, directly in the class body and nowhere else,
// __caravan_pin__ [: T] = (E, E, E), each E a string literal or a name the
// module binds once, before the class, to a string literal. Any other use of
// the name is a fault: the name is reserved for generated callers.
func (r *recognizer) pin(c int, class string, markerAt int) (source.Role, fault) {
	s := r.stmts[c]
	from, to := s.end+1, s.end+1
	if last := s.subtree - 1; last > c {
		to = max(to, r.stmts[last].end)
	}
	uses := -1
	count := 0
	for i := from; i < to && i < len(r.toks); i++ {
		if r.isIdent(i, pinName) {
			if count == 0 {
				uses = i
			}
			count++
		}
	}
	outside, ok := r.pinSets[class]
	if !ok {
		outside = -1
	}
	if count == 0 && outside < 0 {
		return source.Declares, fault{}
	}
	at := outside
	if uses >= 0 {
		at = earliest(at, r.toks[uses].start)
	}
	bad := fault{rank: notLiteralRank, at: at, d: source.ReservedPin(r.pos(markerAt), pinName)}
	if count != 1 || outside >= 0 || !r.canonicalPin(c, uses) {
		return source.Declares, bad
	}
	return source.Calls, fault{}
}

// canonicalPin reports whether the pin token i is the generator's statement.
func (r *recognizer) canonicalPin(c, i int) bool {
	si := r.stmtOf[i]
	if si < 0 {
		return false
	}
	s := r.stmts[si]
	if s.kind != simple || s.owner != c || s.first != i {
		return false
	}
	var value span
	switch {
	case r.isOp(i+1, "="):
		value = span{i + 2, s.end}
	case r.isOp(i+1, ":"):
		eq := -1
		for j := i + 2; j < s.end; j = r.next(j) {
			if r.isOp(j, "=") {
				eq = j
				break
			}
		}
		if eq < 0 {
			return false
		}
		value = span{eq + 1, s.end}
	default:
		return false
	}
	items, ok := r.tuple(value)
	if !ok || len(items) != 3 {
		return false
	}
	for _, it := range items {
		if it.to == it.from+1 && r.toks[it.from].kind == name {
			if !r.pinConstant(c, r.ident(it.from)) {
				return false
			}
			continue
		}
		if _, st := r.literal(it); st != litOK {
			return false
		}
	}
	return true
}

// tuple splits a tuple display, with or without parentheses and with an
// optional trailing comma, into its items. It refuses an assignment inside.
func (r *recognizer) tuple(v span) ([]span, bool) {
	from, to := v.from, v.to
	for from < to && r.isOp(from, "(") && r.toks[from].match == to-1 {
		from, to = from+1, to-1
	}
	var items []span
	p := from
	for j := from; j < to; j = r.next(j) {
		switch {
		case r.isOp(j, "="):
			return nil, false
		case r.isOp(j, ","):
			if j == p {
				return nil, false
			}
			items, p = append(items, span{p, j}), j+1
		}
	}
	if p < to {
		items = append(items, span{p, to})
	}
	return items, true
}

// pinConstant reports whether the class c reads nm as a string literal the
// module binds exactly once, before the class; the class body binds it
// nowhere.
func (r *recognizer) pinConstant(c int, nm string) bool {
	at, ok := r.constants[nm]
	if !ok {
		at = r.constant(nm)
		r.constants[nm] = at
	}
	_, inClass := r.summary[scopeName{r.stmts[c].opens, nm}]
	return at >= 0 && at < c && !inClass
}

// constant returns the statement that binds nm to a string literal, directly
// in the module body or in a module-level if, when the module binds nm
// exactly once and the file holds no global or := of it; or -1.
func (r *recognizer) constant(nm string) int {
	module := -1
	for _, bi := range r.byName[nm] {
		b := r.bindings[bi]
		switch {
		case b.form == walrus || b.form == globalDecl || (b.scope == 0 && module >= 0):
			return -1
		case b.scope == 0:
			module = bi
		}
	}
	if module < 0 {
		return -1
	}
	b := r.bindings[module]
	if !b.simple || (b.form != assigned && b.form != annotated) {
		return -1
	}
	if _, st := r.literal(b.value); st != litOK {
		return -1
	}
	if o := r.stmts[b.stmt].owner; o < 0 || (r.stmts[o].owner < 0 && (r.stmts[o].kind == ifHead || r.stmts[o].ifChain)) {
		return b.stmt
	}
	return -1
}

// stated is the name a marker states: the class's own identifier, as Python
// knows it, or a string set on __name__.
type stated struct {
	name string
	own  bool
}

// names returns the name each marker of the class c states, in text order.
// The SDK takes the name when the marker applies: for a decorator that is the
// class's own identifier, and for a call the string the last C.__name__ = "…"
// between the class and the call sets. A write there that is not a literal,
// and one before the last call in a function, which may or may not have run,
// leave a name that cannot be established: a fault. No other write matters.
func (r *recognizer) names(c int, class string, ms []marker) ([]stated, fault) {
	type set struct {
		stmt int
		v    string
	}
	var sets []set
	var f fault
	last := ms[len(ms)-1].stmt
	if last > c {
		for _, wi := range r.nameSets[class] {
			w := r.writes[wi]
			deferred := !r.scopes[r.stmts[w.stmt].scope].runs
			if w.stmt > last || (w.stmt < c && !deferred) {
				continue
			}
			at := r.stmtAt(w.stmt)
			v, st := r.literal(w.value)
			switch {
			case deferred || !w.simple || st == litNot || st == litNone:
				f = better(f, fault{rank: notLiteralRank, at: at, d: source.NotLiteral(r.pos(ms[0].at), "__name__")})
			case st == litEscape:
				f = better(f, fault{rank: notLiteralRank, at: at, d: source.BadEscape(r.pos(ms[0].at), "__name__")})
			default:
				sets = append(sets, set{w.stmt, v})
			}
		}
	}
	out := make([]stated, len(ms))
	v, next := stated{class, true}, 0
	for k, m := range ms {
		for ; next < len(sets) && sets[next].stmt < m.stmt; next++ {
			v = stated{sets[next].v, false}
		}
		out[k] = v
	}
	return out, f
}
