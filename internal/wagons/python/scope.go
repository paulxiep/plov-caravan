package python

// role is how a name token is used.
type role uint8

const (
	ref         role = iota // read as a value
	attribute               // after a dot
	keywordName             // the name of a keyword argument
	param                   // a parameter or type parameter
	target                  // bound by its statement
	imported                // part of an import statement
	declared                // named by global or nonlocal
	writeBase               // the root of an attribute that is assigned or deleted
)

// form is how a binding binds its name.
type form uint8

const (
	sdkMarker           form = iota + 1 // from caravan_rpc import wagon, or *
	sdkPackage                          // import caravan_rpc, import caravan_rpc.x
	sdkAlias                            // import caravan_rpc as Q
	otherImport                         // any other import
	starImport                          // from M import * of another module; the name is "*"
	classDef                            // class N
	funcDef                             // def N
	assigned                            // N = …
	annotated                           // N: T = …
	annotatedOnly                       // N: T
	augmented                           // N += …
	forTarget                           // for N in …
	withTarget                          // with … as N
	exceptTarget                        // except … as N
	caseCapture                         // case N
	deleted                             // del N
	walrus                              // N := …
	typeAlias                           // type N = …
	parameter                           // def f(N), lambda N
	comprehensionTarget                 // [… for N in …]
	globalDecl                          // global N
	nonlocalDecl                        // nonlocal N
)

// binding is one name bound by one statement.
type binding struct {
	name  string
	stmt  int
	scope int
	form  form
	// simple marks a statement whose only target is this name; value is
	// then the tokens of the value assigned, if any.
	simple bool
	value  span
}

// span is the tokens [from, to).
type span struct{ from, to int }

// attrWrite is an attribute of a name that a statement assigns or deletes:
// base.attr.
type attrWrite struct {
	base, attr string
	stmt       int
	tok        int  // the token of base
	simple     bool // the statement's only target, assigned with =
	value      span
}

// rename is an import of the SDK's marker under another name.
type rename struct {
	stmt int
	as   string
}

// scopeName is a name in a scope.
type scopeName struct {
	scope int
	name  string
}

// summary is what one scope's statements do with one name.
type summary struct {
	bound            bool
	global, nonlocal bool
	first            int // the first statement that binds it
}

// analysis is a parsed file with the use of each name token, the scope each
// token runs in, and every binding of the file.
type analysis struct {
	*parsed
	roles   []role
	scopeOf []int
	stmtOf  []int
	comp    []bool // a bracket that holds a comprehension

	bindings []binding
	writes   []attrWrite
	renames  []rename
	byName   map[string][]int
	summary  map[scopeName]summary
	resolved map[scopeName]bool
	// nested holds the names some scope other than the module binds.
	nested map[string]bool

	// buffers reused from statement to statement
	ss     []int
	opens  []openState
	lams   []lamState
	eqs    []int
	hidden []int
}

// openState is an open bracket during a statement's walk.
type openState struct {
	tok   int
	mark  int // the scope stack's length before the bracket
	comp  int // the scope of the comprehension it holds, or -1
	state compState
	sawIn bool
	from  int // the first token of the current comprehension targets
	first int // the scope stack's length before the first iterable
}

// compState is where a comprehension's walk stands.
type compState uint8

const (
	compElement compState = iota
	compTargets
	compFirst
	compRest
)

// lamState is an open lambda during a statement's walk.
type lamState struct {
	scope     int
	mark      int // the scope stack's length before the lambda
	depth     int // the open brackets around it
	params    bool
	inDefault bool
	dmark     int
}

// keywords are Python's hard keywords: never a binding or a reference.
var keywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true,
	"def": true, "del": true, "elif": true, "else": true, "except": true,
	"finally": true, "for": true, "from": true, "global": true, "if": true,
	"import": true, "in": true, "is": true, "lambda": true, "nonlocal": true,
	"not": true, "or": true, "pass": true, "raise": true, "return": true,
	"try": true, "while": true, "with": true, "yield": true,
}

// augmentedOps are the operators of an augmented assignment.
var augmentedOps = map[string]bool{
	"+=": true, "-=": true, "*=": true, "/=": true, "//=": true, "%=": true, "**=": true,
	">>=": true, "<<=": true, "&=": true, "|=": true, "^=": true, "@=": true,
}

// analyze walks every statement of a parsed file.
func analyze(p *parsed) *analysis {
	n := len(p.toks)
	a := &analysis{parsed: p, roles: make([]role, n), scopeOf: make([]int, n), stmtOf: make([]int, n),
		comp: make([]bool, n), byName: map[string][]int{}, summary: map[scopeName]summary{},
		resolved: map[scopeName]bool{}, nested: map[string]bool{}}
	for i := range a.stmtOf {
		a.stmtOf[i] = -1
	}
	a.markComprehensions()
	for si := range p.stmts {
		a.walk(si)
		a.forms(si)
	}
	for bi, b := range a.bindings {
		a.byName[b.name] = append(a.byName[b.name], bi)
		if b.scope != 0 {
			a.nested[b.name] = true
		}
		k := scopeName{b.scope, b.name}
		s := a.summary[k]
		switch b.form {
		case globalDecl:
			s.global = true
		case nonlocalDecl:
			s.nonlocal = true
		case sdkMarker, sdkPackage, sdkAlias:
			// An import from the SDK in a function binds the SDK's own
			// marker or package: a read of it still reads a spelling of
			// the marker.
		default:
			if !s.bound || b.stmt < s.first {
				s.first = b.stmt
			}
			s.bound = true
		}
		a.summary[k] = s
	}
	return a
}

// markComprehensions marks each bracket that directly holds a for.
func (a *analysis) markComprehensions() {
	var stack []int
	for i := range a.toks {
		switch {
		case a.opener(i):
			stack = append(stack, i)
		case a.closer(i):
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case len(stack) > 0 && a.isName(i, "for"):
			a.comp[stack[len(stack)-1]] = true
		}
	}
}

func (a *analysis) newScope(k scopeKind, parent int) int {
	a.scopes = append(a.scopes, scope{kind: k, parent: parent})
	return len(a.scopes) - 1
}

func (a *analysis) bind(name string, stmt, sc int, f form) *binding {
	a.bindings = append(a.bindings, binding{name: name, stmt: stmt, scope: sc, form: f})
	return &a.bindings[len(a.bindings)-1]
}

// walk reads one statement's tokens in order: the scope each runs in, the
// lambdas and comprehensions that open scopes, their parameters and
// targets, walrus targets and keyword argument names.
func (a *analysis) walk(si int) {
	s := a.stmts[si]
	ss := append(a.ss[:0], s.scope)
	opens, lams := a.opens[:0], a.lams[:0]
	for i := s.first; i < s.end; i++ {
		a.stmtOf[i] = si
		if a.closer(i) {
			lams, ss = endLambdas(lams, ss, len(opens), true)
			if n := len(opens); n > 0 {
				ss = ss[:opens[n-1].mark]
				opens = opens[:n-1]
			}
			a.scopeOf[i] = ss[len(ss)-1]
			continue
		}
		cur := ss[len(ss)-1]
		a.scopeOf[i] = cur
		if a.opener(i) {
			o := openState{tok: i, mark: len(ss), comp: -1}
			if a.comp[i] {
				o.comp = a.newScope(comprehensionScope, cur)
				ss = append(ss, o.comp)
			}
			opens = append(opens, o)
			continue
		}
		depth := len(opens)
		var top *openState
		if depth > 0 && opens[depth-1].comp >= 0 {
			top = &opens[depth-1]
		}
		var lam *lamState
		if n := len(lams); n > 0 && lams[n-1].depth == depth {
			lam = &lams[n-1]
		}
		t := a.toks[i]
		if t.kind == op {
			if lam != nil && lam.params {
				if a.isOp(i, ":") || a.isOp(i, ",") {
					if lam.inDefault {
						ss, lam.inDefault = ss[:lam.dmark], false
					}
					lam.params = !a.isOp(i, ":")
				} else if a.isOp(i, "=") && !lam.inDefault {
					lam.inDefault, lam.dmark = true, len(ss)
					ss = append(ss, a.scopes[lam.scope].parent)
				}
				continue
			}
			if a.isOp(i, ",") || a.isOp(i, "=") {
				lams, ss = endLambdas(lams, ss, depth, false)
			}
			continue
		}
		if t.kind != name {
			continue
		}
		if i > s.first && a.isOp(i-1, ".") {
			a.roles[i] = attribute
			continue
		}
		word := a.text(i)
		switch {
		case word == "lambda":
			sc := a.newScope(lambdaScope, cur)
			lams = append(lams, lamState{scope: sc, mark: len(ss), depth: depth, params: true})
			ss = append(ss, sc)
			continue
		case word == "for" || (word == "async" && a.isName(i+1, "for")):
			lams, ss = endLambdas(lams, ss, depth, false)
			if top != nil && word == "for" {
				if top.state == compFirst {
					ss = ss[:top.first]
				}
				top.state, top.from = compTargets, i+1
			}
			continue
		case word == "in":
			if top != nil && top.state == compTargets {
				a.targets(si, top.from, i, top.comp, comprehensionTarget, false, span{})
				top.state = compRest
				if !top.sawIn {
					top.sawIn, top.state, top.first = true, compFirst, len(ss)
					ss = append(ss, a.scopes[top.comp].parent)
				}
			}
			continue
		case word == "if":
			if top != nil && top.state == compFirst {
				ss, top.state = ss[:top.first], compRest
			}
			continue
		}
		if lam != nil && lam.params && !lam.inDefault {
			if a.isName(i-1, "lambda") || a.isOp(i-1, ",") || a.isOp(i-1, "*") || a.isOp(i-1, "**") {
				a.roles[i] = param
				a.bind(a.ident(i), si, lam.scope, parameter)
			}
			continue
		}
		if i+1 < s.end && a.isOp(i+1, ":=") {
			a.roles[i] = target
			a.bind(a.ident(i), si, a.walrusScope(cur), walrus)
			continue
		}
		if depth > 0 && a.isOp(i+1, "=") && (a.isOp(i-1, "(") || a.isOp(i-1, ",")) && a.isOp(opens[depth-1].tok, "(") {
			a.roles[i] = keywordName
		}
	}
	a.ss, a.opens, a.lams = ss, opens, lams
}

// endLambdas ends the lambdas opened at depth or deeper: all of them when a
// bracket closes, and otherwise those whose parameters are read.
func endLambdas(lams []lamState, ss []int, depth int, closing bool) ([]lamState, []int) {
	for n := len(lams); n > 0; n-- {
		l := lams[n-1]
		if l.depth < depth || (l.params && !closing) {
			break
		}
		ss, lams = ss[:l.mark], lams[:n-1]
	}
	return lams, ss
}

// walrusScope returns the scope a := in sc binds in: the nearest that is not
// a comprehension.
func (a *analysis) walrusScope(sc int) int {
	for sc > 0 && a.scopes[sc].kind == comprehensionScope {
		sc = a.scopes[sc].parent
	}
	return sc
}

// forms records the bindings a statement makes by its kind.
func (a *analysis) forms(si int) {
	s := a.stmts[si]
	f, e := s.first, s.end
	if a.isName(f, "async") {
		f++
	}
	switch s.kind {
	case simple:
		a.simpleForms(si)
	case defHead, classHead:
		n := f + 1
		if n < e && a.toks[n].kind == name && !keywords[a.text(n)] {
			a.roles[n] = target
			fm := funcDef
			if s.kind == classHead {
				fm = classDef
			}
			a.bind(a.ident(n), si, s.scope, fm)
			n++
		}
		if n < e && a.isOp(n, "[") {
			a.params(n, -1, -1)
			n = a.next(n)
		}
		if s.kind == defHead && n < e && a.isOp(n, "(") {
			a.params(n, si, s.opens)
		}
	case forHead:
		if in := a.find(f+1, e, "in"); in >= 0 {
			a.targets(si, f+1, in, s.scope, forTarget, false, span{})
		}
	case withHead:
		a.withItems(si, f+1, e)
	case exceptHead:
		if as := a.find(f+1, e, "as"); as >= 0 {
			a.targets(si, as+1, e, s.scope, exceptTarget, false, span{})
		}
	case caseHead:
		end := a.find(f+1, e, "if")
		if end < 0 {
			end = e
		}
		a.stmts[si].pattern = end
		a.captures(si, f+1, end)
	}
}

// simpleForms records the bindings of a simple statement.
func (a *analysis) simpleForms(si int) {
	s := a.stmts[si]
	f, e := s.first, s.end
	switch {
	case a.isName(f, "import"):
		a.imports(si, f+1, e)
	case a.isName(f, "from"):
		a.fromImport(si, f+1, e)
	case a.isName(f, "global") || a.isName(f, "nonlocal"):
		fm := globalDecl
		if a.isName(f, "nonlocal") {
			fm = nonlocalDecl
		}
		for i := f + 1; i < e; i++ {
			if a.toks[i].kind == name {
				a.roles[i] = declared
				a.bind(a.ident(i), si, s.scope, fm)
			}
		}
	case a.isName(f, "del"):
		a.targets(si, f+1, e, s.scope, deleted, false, span{})
	case a.isName(f, "type") && f+2 < e && a.toks[f+1].kind == name && (a.isOp(f+2, "=") || a.isOp(f+2, "[")):
		a.roles[f+1] = target
		a.bind(a.ident(f+1), si, s.scope, typeAlias)
		if a.isOp(f+2, "[") {
			a.params(f+2, -1, -1)
		}
	default:
		a.assignment(si)
	}
}

// assignment records the targets of an assignment, an annotated or an
// augmented assignment. An expression statement binds nothing.
func (a *analysis) assignment(si int) {
	s := a.stmts[si]
	f, e := s.first, s.end
	eqs := a.eqs[:0]
	aug, colon, lambdas := -1, -1, 0
	for j := f; j < e; j = a.next(j) {
		switch {
		case a.isName(j, "lambda"):
			lambdas++
		case a.isOp(j, ":"):
			if lambdas > 0 {
				lambdas--
			} else if colon < 0 && aug < 0 && len(eqs) == 0 {
				colon = j
			}
		case a.isOp(j, "="):
			if lambdas == 0 {
				eqs = append(eqs, j)
			}
		case a.toks[j].kind == op && aug < 0 && colon < 0 && len(eqs) == 0 && augmentedOps[a.text(j)]:
			aug = j
		}
	}
	a.eqs = eqs
	switch {
	case aug >= 0:
		a.targets(si, f, aug, s.scope, augmented, false, span{})
	case colon >= 0 && len(eqs) > 0:
		a.targets(si, f, colon, s.scope, annotated, true, span{eqs[0] + 1, e})
	case colon >= 0:
		a.targets(si, f, colon, s.scope, annotatedOnly, false, span{})
	case len(eqs) > 0:
		value := span{eqs[len(eqs)-1] + 1, e}
		from := f
		for _, q := range eqs {
			a.targets(si, from, q, s.scope, assigned, len(eqs) == 1, value)
			from = q + 1
		}
	}
}

// targets records the names a target list [from, to) binds and the
// attributes it assigns. Parentheses around a target, or around the name an
// attribute is taken from, change nothing: (rpc).wagon and ((rpc.wagon)) are
// rpc.wagon. A name inside a subscript, a call or an operand that a trailer
// follows is a reference. single marks a statement with this one target list.
func (a *analysis) targets(si, from, to, sc int, f form, single bool, value span) {
	// hidden holds, for each open bracket and for none, how many of the
	// brackets up to it are not a tuple, a list display or a group.
	hidden := append(a.hidden[:0], 0)
	for i := from; i < to; i++ {
		if a.opener(i) {
			h := hidden[len(hidden)-1]
			after := a.toks[i].match + 1
			if (i != from && a.atomEnd(i-1)) || (after < to && a.trailer(after)) {
				h++
			}
			hidden = append(hidden, h)
			continue
		}
		if a.closer(i) {
			if len(hidden) > 1 {
				hidden = hidden[:len(hidden)-1]
			}
			continue
		}
		if a.toks[i].kind != name || a.roles[i] != ref || keywords[a.text(i)] {
			continue
		}
		l, r := a.grouped(i, i+1)
		if r+1 < to && a.isOp(r, ".") && a.toks[r+1].kind == name {
			wl, wr := a.grouped(l, r+2)
			depth := len(hidden) - 1 - (i - wl) // the brackets around the whole target
			if (wr < to && a.trailer(wr)) || depth < 0 || hidden[depth] > 0 {
				continue
			}
			a.roles[i] = writeBase
			if f != annotatedOnly {
				a.writes = append(a.writes, attrWrite{base: a.ident(i), attr: a.ident(r + 1), stmt: si, tok: i,
					simple: single && wl == from && wr == to && f == assigned, value: value})
			}
			continue
		}
		if hidden[len(hidden)-1] > 0 || (r < to && a.trailer(r)) {
			continue
		}
		a.roles[i] = target
		if f == annotatedOnly && a.scopes[sc].kind != functionScope {
			continue // a bare annotation binds a name only in a function, where it makes it local
		}
		b := a.bind(a.ident(i), si, sc, f)
		if single && l == from && r == to {
			b.simple, b.value = true, value
		}
	}
	a.hidden = hidden
}

// params records the parameters of the bracket at open: of a def when stmt
// is not -1, else type parameters, which bind nothing the rules read.
func (a *analysis) params(open, stmt, sc int) {
	end := a.toks[open].match
	for j := open + 1; j < end; j = a.next(j) {
		if a.toks[j].kind != name || keywords[a.text(j)] {
			continue
		}
		if a.isOp(j-1, "(") || a.isOp(j-1, "[") || a.isOp(j-1, ",") || a.isOp(j-1, "*") || a.isOp(j-1, "**") {
			a.roles[j] = param
			if stmt >= 0 {
				a.bind(a.ident(j), stmt, sc, parameter)
			}
		}
	}
}

// withItems records the targets of the items of a with header [from, to),
// parenthesized or not.
func (a *analysis) withItems(si, from, to int) {
	lo, hi := from, to
	if a.isOp(from, "(") && a.toks[from].match == to-1 && a.find(from+1, to-1, "as") >= 0 {
		lo, hi = from+1, to-1
	}
	item := lo
	for j := lo; ; {
		if j >= hi || a.isOp(j, ",") {
			end := min(j, hi)
			if as := a.find(item, end, "as"); as >= 0 {
				a.targets(si, as+1, end, a.stmts[si].scope, withTarget, false, span{})
			}
			if j >= hi {
				return
			}
			item, j = j+1, j+1
			continue
		}
		j = a.next(j)
	}
}

// captures records the capture names of a case pattern [from, to): a name
// that is not dotted, called, a keyword name or the wildcard.
func (a *analysis) captures(si, from, to int) {
	for i := from; i < to; i++ {
		if a.toks[i].kind != name || a.roles[i] != ref {
			continue
		}
		w := a.text(i)
		if keywords[w] || w == "_" || a.isOp(i+1, ".") || a.isOp(i+1, "(") || a.isOp(i+1, "=") {
			continue
		}
		a.roles[i] = target
		a.bind(a.ident(i), si, a.stmts[si].scope, caseCapture)
	}
}

// imports records the bindings of import a.b, import a as b.
func (a *analysis) imports(si, from, to int) {
	item := from
	for j := from; ; j = a.next(j) {
		if j < to && !a.isOp(j, ",") {
			continue
		}
		a.importItem(si, item, min(j, to))
		if j >= to {
			return
		}
		item = j + 1
	}
}

func (a *analysis) importItem(si, p, q int) {
	a.markImported(p, q)
	if p >= q || a.toks[p].kind != name {
		return
	}
	sc := a.stmts[si].scope
	as := a.find(p, q, "as")
	switch {
	case as >= 0 && as+1 < q:
		f := otherImport
		if as == p+1 && a.isIdent(p, "caravan_rpc") {
			f = sdkAlias
		}
		a.bind(a.ident(as+1), si, sc, f)
	case as < 0:
		f := otherImport
		if a.isIdent(p, "caravan_rpc") {
			f = sdkPackage
		}
		a.bind(a.ident(p), si, sc, f)
	}
}

// fromImport records the bindings of from M import …, and each import that
// renames the SDK's marker.
func (a *analysis) fromImport(si, from, to int) {
	a.markImported(from, to)
	j, relative := from, false
	for j < to && (a.isOp(j, ".") || a.isOp(j, "...")) {
		j, relative = j+1, true
	}
	imp := a.find(j, to, "import")
	if imp < 0 {
		return
	}
	sdk := !relative && imp == j+1 && a.isIdent(j, "caravan_rpc")
	sc := a.stmts[si].scope
	lo, hi := imp+1, to
	if lo < hi && a.isOp(lo, "(") {
		lo, hi = lo+1, min(a.toks[lo].match, to)
	}
	if hi-lo == 1 && a.isOp(lo, "*") {
		if sdk {
			a.bind("wagon", si, sc, sdkMarker)
		} else {
			a.bind("*", si, sc, starImport)
		}
		return
	}
	item := lo
	for k := lo; ; k++ {
		if k < hi && !a.isOp(k, ",") {
			continue
		}
		end := min(k, hi)
		if item < end && a.toks[item].kind == name {
			bound := a.ident(item)
			if as := a.find(item, end, "as"); as >= 0 && as+1 < end {
				bound = a.ident(as + 1)
			}
			switch {
			case sdk && a.isIdent(item, "wagon") && bound != "wagon":
				a.renames = append(a.renames, rename{stmt: si, as: bound})
				a.bind(bound, si, sc, otherImport)
			case sdk && a.isIdent(item, "wagon"):
				a.bind("wagon", si, sc, sdkMarker)
			default:
				a.bind(bound, si, sc, otherImport)
			}
		}
		if k >= hi {
			return
		}
		item = k + 1
	}
}

func (a *analysis) markImported(from, to int) {
	for i := from; i < to; i++ {
		if a.toks[i].kind == name {
			a.roles[i] = imported
		}
	}
}

// find returns the first name word at the top level of [from, to), or -1.
func (a *analysis) find(from, to int, word string) int {
	for j := from; j < to; j = a.next(j) {
		if a.isName(j, word) {
			return j
		}
	}
	return -1
}

// trailer reports whether the token at i continues a primary: . ( [.
func (a *analysis) trailer(i int) bool {
	return a.isOp(i, ".") || a.isOp(i, "(") || a.isOp(i, "[")
}

// grouped widens the tokens [from, to), an operand, over the parentheses
// that hold nothing else. Parentheses after an operand are a call's.
func (a *analysis) grouped(from, to int) (int, int) {
	for from > 0 && a.isOp(from-1, "(") && a.toks[from-1].match == to && !(from > 1 && a.atomEnd(from-2)) {
		from, to = from-1, to+1
	}
	return from, to
}

// atomEnd reports whether the token at i ends an operand, so that a bracket
// after it is a call or a subscript.
func (a *analysis) atomEnd(i int) bool {
	t := a.toks[i]
	switch t.kind {
	case name:
		w := a.text(i)
		return !keywords[w] || w == "None" || w == "True" || w == "False"
	case number, str, fend:
		return true
	case op:
		return a.closer(i)
	}
	return false
}

// resolvesToModule reports whether the name token at i, read where it
// stands, names the module's binding of the name and not a parameter or a
// local of an enclosing function, lambda or comprehension, or a class
// attribute bound before it in the class body. A local import from the SDK
// does not count as such a binding: it binds the SDK's own name.
func (a *analysis) resolvesToModule(i int) bool {
	w := a.ident(i)
	if !a.nested[w] {
		return true
	}
	sc := a.scopeOf[i]
	if a.scopes[sc].kind == classScope {
		if s, ok := a.summary[scopeName{sc, w}]; ok && s.bound && s.first < a.stmtOf[i] {
			return false
		}
		sc = a.scopes[sc].parent
	}
	var path []int
	result := true
	for sc > 0 {
		k := scopeName{sc, w}
		if r, ok := a.resolved[k]; ok {
			result = r
			break
		}
		path = append(path, sc)
		sum := a.summary[k]
		kind := a.scopes[sc].kind
		if kind == functionScope && sum.global {
			break
		}
		if kind != classScope && (sum.bound || sum.nonlocal) {
			result = false
			break
		}
		sc = a.scopes[sc].parent
	}
	for _, p := range path {
		a.resolved[scopeName{p, w}] = result
	}
	return result
}
