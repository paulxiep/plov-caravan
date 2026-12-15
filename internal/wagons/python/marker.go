package python

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// marker is one marker of a class: a decorator (P1) or a call statement
// (P2). Each is one registration the SDK would make.
type marker struct {
	stmt int  // the decorator, or the call statement
	at   int  // offset of the @, or of the statement's first token
	args span // the argument tokens; from is -1 when it has no arguments
	bad  bool // a decorator that starts with the marker in another form
}

// decoClass is what a decorator is to the rules.
type decoClass uint8

const (
	otherDeco   decoClass = iota // not the SDK's marker
	unknownDeco                  // a spelling of the marker whose identity is not established
	plainDeco                    // @REF
	callDeco                     // @REF(ARGS)
	badDeco                      // starts with REF, in another form
)

// fault is an error found in a class's markers, ranked in the code table's
// order: marker-malformed before marker-not-literal.
type fault struct {
	rank int // 0 for none
	at   int // the offset of the fault in the text, which orders faults of one rank
	d    diag.Diagnostic
}

const (
	malformedRank  = 1
	notLiteralRank = 2
)

// better returns the fault reported of two: the lower rank, then the first
// in the text.
func better(x, y fault) fault {
	if y.rank == 0 || (x.rank != 0 && (x.rank < y.rank || (x.rank == y.rank && x.at <= y.at))) {
		return x
	}
	return y
}

// recognizer applies the marker rules to an analysed file.
type recognizer struct {
	*analysis
	lines     *source.Lines
	roots     roots
	p2s       map[int][]marker // class statement to its call markers
	nameSets  map[string][]int // a module-scope name to the writes of its __name__
	pinSets   map[string]int   // a module-scope name to the first write of its pin
	constants map[string]int   // a name a pin uses to the statement that binds it, or -1
	// onlyMarkers records, for a class a call names, whether its
	// decorators are all SDK markers.
	onlyMarkers map[int]bool
	file        source.File
}

func (r *recognizer) pos(offset int) source.Position { return r.lines.At(offset) }

func (r *recognizer) report(d diag.Diagnostic) { r.file.Findings = append(r.file.Findings, d) }

// run applies the rules in their order: identity, then position, then
// arguments, pins, names and the agreement of a class's markers.
func (r *recognizer) run() source.File {
	for _, rn := range r.renames {
		r.report(source.MarkerRenamed(r.pos(r.stmtAt(rn.stmt)), rn.as))
	}
	unbound := map[string]int{}
	for _, rt := range r.roots.all() {
		if rt.ok || rt.use < 0 {
			continue
		}
		at := rt.prevent
		if at < 0 {
			at = rt.use
		}
		if first, ok := unbound[rt.name]; ok {
			at = min(at, first)
		}
		unbound[rt.name] = at
	}
	for nm, at := range unbound {
		r.report(source.NotBound(r.pos(at), nm))
	}
	for wi, w := range r.writes {
		if (w.attr != "__name__" && w.attr != pinName) || !r.resolvesToModule(w.tok) {
			continue
		}
		if w.attr == pinName {
			if _, ok := r.pinSets[w.base]; !ok {
				r.pinSets[w.base] = r.stmtAt(w.stmt)
			}
			continue
		}
		r.nameSets[w.base] = append(r.nameSets[w.base], wi)
	}
	r.references()
	r.classes()
	slices.SortStableFunc(r.file.Declarations, func(x, y source.Declaration) int {
		return x.Markers[0].Offset - y.Markers[0].Offset
	})
	diag.Diagnostics(r.file.Findings).Sort()
	return r.file
}

// references reads every use of an established spelling that is not the
// head of a decorator: a P2 call statement, another call, or a reference.
func (r *recognizer) references() {
	skip := 0
	for i, t := range r.toks {
		if i < skip || t.kind != name || r.roles[i] != ref {
			continue
		}
		rt, e := r.spelled(r.roots, i)
		si := r.stmtOf[i]
		if rt == nil || !rt.ok || si < 0 {
			continue
		}
		s := r.stmts[si]
		if s.kind == decorator && i == s.first+1 {
			skip = s.end
			continue
		}
		if e < s.end && r.isOp(e, "(") && !(s.kind == caseHead && i < s.pattern) {
			end := r.toks[e].match
			if c, m, ok := r.p2(si, i, e, end); ok {
				r.p2s[c] = append(r.p2s[c], m)
				skip = s.end
				continue
			}
			r.report(source.OtherCall(r.pos(t.start)))
			skip = end + 1
			continue
		}
		if r.resolvesToModule(i) {
			r.report(source.BareReference(r.pos(t.start)))
		}
	}
}

// p2 reads the call at the reference i, whose arguments open at the token
// e and close at end, as a P2 statement in the module scope: REF(Y),
// REF(ARGS)(Y), X = REF(Y) or X = REF(ARGS)(Y). It returns the class Y.
func (r *recognizer) p2(si, i, e, end int) (int, marker, bool) {
	s := r.stmts[si]
	if s.kind != simple || s.scope != 0 {
		return 0, marker{}, false
	}
	if i != s.first && (i != s.first+2 || r.toks[s.first].kind != name || !r.isOp(s.first+1, "=")) {
		return 0, marker{}, false
	}
	y, args := -1, span{-1, -1}
	switch {
	case end+1 == s.end:
		if end == e+2 && r.toks[e+1].kind == name {
			y = e + 1
		}
	case r.isOp(end+1, "(") && r.toks[end+1].match == end+3 && end+4 == s.end && r.toks[end+2].kind == name:
		y, args = end+2, span{e + 1, end}
	}
	if y < 0 {
		return 0, marker{}, false
	}
	c := r.p2Class(si, r.ident(y))
	if c < 0 {
		return 0, marker{}, false
	}
	return c, marker{stmt: si, at: r.stmtAt(si), args: args}, true
}

// p2Class returns the class statement that binds y for the P2 statement si:
// the one binding of y in the file, other than the statement's own target,
// a module-scope class before it whose decorators are all SDK markers; or -1.
func (r *recognizer) p2Class(si int, y string) int {
	c := -1
	for _, bi := range r.byName[y] {
		b := r.bindings[bi]
		if b.stmt == si {
			continue
		}
		if c >= 0 || b.form != classDef || b.scope != 0 || b.stmt > si {
			return -1
		}
		c = b.stmt
	}
	if c < 0 {
		return -1
	}
	marked, ok := r.onlyMarkers[c]
	if !ok {
		marked = true
		for _, d := range r.decorators(c) {
			if k, _ := r.decoKind(d); k == otherDeco || k == unknownDeco {
				marked = false
			}
		}
		r.onlyMarkers[c] = marked
	}
	if !marked {
		return -1
	}
	return c
}

// decorators returns the decorator statements directly before statement c,
// in order.
func (r *recognizer) decorators(c int) []int {
	d := c
	for d > 0 && r.stmts[d-1].kind == decorator && r.stmts[d-1].owner == r.stmts[c].owner {
		d--
	}
	out := make([]int, 0, c-d)
	for ; d < c; d++ {
		out = append(out, d)
	}
	return out
}

// decoKind classifies a decorator and returns its argument tokens.
func (r *recognizer) decoKind(d int) (decoClass, span) {
	s := r.stmts[d]
	h := s.first + 1
	if h >= s.end || r.toks[h].kind != name || r.roles[h] != ref {
		return otherDeco, span{}
	}
	rt, e := r.spelled(r.roots, h)
	switch {
	case rt == nil:
		return otherDeco, span{}
	case !rt.ok:
		return unknownDeco, span{}
	case e == s.end:
		return plainDeco, span{-1, -1}
	case r.isOp(e, "(") && r.toks[e].match+1 == s.end:
		return callDeco, span{e + 1, r.toks[e].match}
	}
	return badDeco, span{-1, -1}
}

// classes decides every class, def and stray decorator line.
func (r *recognizer) classes() {
	var run []int
	for si, s := range r.stmts {
		if s.kind == decorator {
			if len(run) > 0 && r.stmts[run[0]].owner != s.owner {
				r.notOnClass(run)
				run = run[:0]
			}
			run = append(run, si)
			continue
		}
		attached := len(run) > 0 && r.stmts[run[0]].owner == s.owner
		if !attached {
			r.notOnClass(run)
			run = run[:0]
		}
		switch s.kind {
		case classHead:
			r.class(si, run)
		default:
			r.notOnClass(run)
		}
		run = run[:0]
	}
	r.notOnClass(run)
}

// notOnClass warns once for a run of decorators that is not on a class, at
// its first SDK marker.
func (r *recognizer) notOnClass(run []int) {
	for _, d := range run {
		if k, _ := r.decoKind(d); k >= plainDeco {
			r.report(source.NotOnClass(r.pos(r.stmtAt(d))))
			return
		}
	}
}

// class decides one class from its decorators and its P2 markers.
func (r *recognizer) class(c int, run []int) {
	s := r.stmts[c]
	var ms []marker
	others := false
	for _, d := range run {
		k, args := r.decoKind(d)
		if k < plainDeco {
			others = true
			continue
		}
		ms = append(ms, marker{stmt: d, at: r.stmtAt(d), args: args, bad: k == badDeco})
	}
	ms = append(ms, r.p2s[c]...)
	if len(ms) == 0 {
		return
	}
	n := s.first + 1
	first := r.pos(ms[0].at)
	switch {
	case n >= s.end || r.toks[n].kind != name:
		r.report(source.NotOnClass(first))
	case s.scope != 0:
		r.report(source.Nested(first))
	case others:
		r.report(source.OtherDecorator(first, r.text(n)))
	default:
		r.declare(c, n, ms)
	}
}

// declare reads the markers of a module-scope class whose decorators are
// all SDK markers: the first fault, else one declaration or a conflict. n is
// the class name's token.
func (r *recognizer) declare(c, n int, ms []marker) {
	class := r.ident(n)
	var best fault
	descs := make([]*string, len(ms))
	for k, m := range ms {
		var f fault
		if m.bad {
			f = fault{rank: malformedRank, at: m.at, d: source.BadForm(r.pos(m.at))}
		} else {
			descs[k], f = r.arguments(m)
		}
		best = better(best, f)
	}
	role, pf := r.pin(c, class, ms[0].at)
	names, nf := r.names(c, class, ms)
	if best = better(better(best, pf), nf); best.rank != 0 {
		r.report(best.d)
		return
	}
	for k := 1; k < len(ms); k++ {
		if names[k].name != names[0].name || !sameDesc(descs[k], descs[0]) {
			r.report(source.Conflict(r.pos(ms[0].at), r.text(n)))
			return
		}
	}
	nm := names[0].name
	if names[0].own && descs[0] == nil {
		nm = r.text(n) // checked as the source spells it: only an ASCII name is listed
	}
	d := source.Declaration{Role: role, Name: nm, Description: descs[0]}
	for _, m := range ms {
		d.Markers = append(d.Markers, r.pos(m.at))
	}
	r.file.Declarations = append(r.file.Declarations, d)
}

func sameDesc(x, y *string) bool {
	return (x == nil) == (y == nil) && (x == nil || *x == *y)
}

// arguments reads a marker's arguments: description=DESC at most once,
// nothing else. Of its faults, the first marker-malformed in the text is
// reported, else the first marker-not-literal.
func (r *recognizer) arguments(m marker) (*string, fault) {
	if m.args.from < 0 {
		return nil, fault{}
	}
	at := r.pos(m.at)
	var mal, lit fault
	set := func(f *fault, rank, offset int, d diag.Diagnostic) {
		if f.rank == 0 {
			*f = fault{rank: rank, at: offset, d: d}
		}
	}
	var desc *string
	seen := false
	from, to := m.args.from, m.args.to
	for p := from; p < to; {
		q := p
		for q < to && !r.isOp(q, ",") {
			q = r.next(q)
		}
		offset := r.toks[min(p, to-1)].start
		switch {
		case p == q:
			set(&mal, malformedRank, offset, source.BadForm(at))
		case r.isOp(p, "*") || r.isOp(p, "**"):
			set(&lit, notLiteralRank, offset, source.Unpacked(at))
		case r.toks[p].kind == name && q > p+1 && r.isOp(p+1, "="):
			switch kw := r.ident(p); {
			case kw == "local":
				set(&mal, malformedRank, offset, source.Retired(at, "local"))
			case kw != "description":
				set(&mal, malformedRank, offset, source.UnknownArgument(at, r.text(p)))
			case seen:
				set(&mal, malformedRank, offset, source.Repeated(at, "description"))
			case q == p+2:
				seen = true
				set(&mal, malformedRank, offset, source.BadForm(at))
			default:
				seen = true
				v, st := r.literal(span{p + 2, q})
				switch st {
				case litOK:
					desc = &v
				case litNot:
					set(&lit, notLiteralRank, offset, source.NotLiteral(at, "description"))
				case litEscape:
					set(&lit, notLiteralRank, offset, source.BadEscape(at, "description"))
				}
			}
		default:
			set(&mal, malformedRank, offset, source.BadForm(at))
		}
		if q+1 == to && r.isOp(q, ",") && q > from {
			break
		}
		p = q + 1
	}
	if f := better(mal, lit); f.rank != 0 {
		return nil, f
	}
	return desc, fault{}
}
