package python

// stmtKind is what a statement is.
type stmtKind uint8

const (
	simple stmtKind = iota
	decorator
	ifHead
	elifHead
	elseHead
	whileHead
	forHead
	tryHead
	exceptHead
	finallyHead
	withHead
	defHead
	classHead
	matchHead
	caseHead
)

// headers maps the keyword that starts a compound statement to its kind.
// match and case are soft keywords, decided by their shape.
var headers = map[string]stmtKind{
	"if": ifHead, "elif": elifHead, "else": elseHead, "while": whileHead, "for": forHead,
	"try": tryHead, "except": exceptHead, "finally": finallyHead, "with": withHead,
	"def": defHead, "class": classHead,
}

// stmt is one statement: a simple statement, a decorator line, or the header
// of a compound statement, whose block is the statements it owns.
type stmt struct {
	kind stmtKind
	// first and end are its tokens [first, end); a header ends before its
	// colon.
	first, end int
	// owner is the header whose block holds it, or -1 in the module body.
	owner int
	// scope is the scope its tokens run in; opens is, for a def or class,
	// the scope of its body.
	scope, opens int
	// subtree is, for a header, the index past the last statement of its
	// block, nested blocks included.
	subtree int
	// ifChain marks an elif or else that continues an if.
	ifChain bool
	// pattern is, for a case header, the token past its pattern.
	pattern int
}

// isHeader reports whether the statement owns a block.
func (s *stmt) isHeader() bool { return s.kind > decorator }

// scopeKind is what a scope is.
type scopeKind uint8

const (
	moduleScope scopeKind = iota
	functionScope
	classScope
	lambdaScope
	comprehensionScope
)

// scope is one namespace that names resolve in.
type scope struct {
	kind   scopeKind
	parent int // -1 for the module
	// runs is whether the scope runs once, where it stands, as the module
	// does: the module, or a class body in no function.
	runs bool
}

// parsed is a file split into statements and scopes.
type parsed struct {
	src    []byte
	toks   []token
	names  map[int]string // see lexed
	stmts  []stmt
	scopes []scope
}

// builder makes the statements of a file from its logical lines.
type builder struct {
	*parsed
	path     []int       // the headers on the current path, outermost first
	lastHead map[int]int // owner+1 to the last header in its block
}

// level is one open block: its indentation and the header that owns it.
type level struct{ indent, owner int }

// statements builds the block structure of a file. A line indented more than
// its block with no header to open is read in that block; a dedent to no
// earlier level closes the blocks deeper than it. A program that does not
// compile is read as its tokens are.
func statements(src []byte, lx lexed) *parsed {
	b := builder{parsed: &parsed{src: src, toks: lx.toks, names: lx.names, scopes: []scope{{kind: moduleScope, parent: -1, runs: true}}},
		lastHead: map[int]int{}}
	stack := []level{{indent: 0, owner: -1}}
	pending := -1
	for _, ln := range lx.lines {
		top := stack[len(stack)-1]
		if pending >= 0 && ln.indent > top.indent {
			stack = append(stack, level{indent: ln.indent, owner: pending})
		} else {
			for len(stack) > 1 && ln.indent < stack[len(stack)-1].indent {
				stack = stack[:len(stack)-1]
			}
		}
		pending = b.line(ln.first, ln.end, stack[len(stack)-1].owner)
	}
	for _, h := range b.path {
		b.stmts[h].subtree = len(b.stmts)
	}
	return b.parsed
}

// line reads one logical line into statements owned by owner. It returns the
// header whose block the next lines open, or -1.
func (b *builder) line(first, end, owner int) int {
	if b.isOp(first, "@") {
		b.add(decorator, first, end, owner)
		return -1
	}
	colon := -1
	k := b.headerKind(first, end, owner)
	if k != simple {
		colon = b.headerColon(first, end)
	}
	if colon < 0 {
		b.simples(first, end, owner)
		return -1
	}
	h := b.add(k, first, colon, owner)
	if colon+1 == end {
		return h
	}
	// A block on the header's own line holds simple statements only.
	b.simples(colon+1, end, h)
	return -1
}

// headerKind returns the kind of the compound statement that starts at i, or
// simple.
func (b *builder) headerKind(i, end, owner int) stmtKind {
	if b.toks[i].kind != name {
		return simple
	}
	word := b.text(i)
	if word == "async" && i+1 < end {
		if k, ok := headers[b.text(i+1)]; ok && (k == defHead || k == forHead || k == withHead) {
			return k
		}
		return simple
	}
	if k, ok := headers[word]; ok {
		return k
	}
	switch word {
	case "match":
		if i+1 < end && b.subjectStart(i+1) && b.headerColon(i, end) == end-1 {
			return matchHead
		}
	case "case":
		if owner >= 0 && b.stmts[owner].kind == matchHead {
			return caseHead
		}
	}
	return simple
}

// subjectStart reports whether the token at i can start the subject of a
// match statement, so that match is not a name being assigned or read.
func (b *builder) subjectStart(i int) bool {
	t := b.toks[i]
	if t.kind != op {
		return true
	}
	switch b.text(i) {
	case "(", "[", "{", "-", "+", "~", "*":
		return true
	}
	return false
}

// headerColon returns the colon that ends the header starting at i, or -1.
// The colon of a lambda is not it.
func (b *builder) headerColon(i, end int) int {
	lambdas := 0
	for j := i; j < end; j = b.next(j) {
		switch {
		case b.isName(j, "lambda"):
			lambdas++
		case b.isOp(j, ":"):
			if lambdas == 0 {
				return j
			}
			lambdas--
		}
	}
	return -1
}

// simples adds the simple statements of [i, end), separated by semicolons.
func (b *builder) simples(i, end, owner int) {
	start := i
	for j := i; j < end; j = b.next(j) {
		if b.isOp(j, ";") {
			if j > start {
				b.add(simple, start, j, owner)
			}
			start = j + 1
		}
	}
	if end > start {
		b.add(simple, start, end, owner)
	}
}

// add appends a statement and returns its index.
func (b *builder) add(k stmtKind, first, end, owner int) int {
	i := len(b.stmts)
	for len(b.path) > 0 && b.path[len(b.path)-1] != owner {
		b.stmts[b.path[len(b.path)-1]].subtree = i
		b.path = b.path[:len(b.path)-1]
	}
	s := stmt{kind: k, first: first, end: end, owner: owner, subtree: i + 1, pattern: end}
	if owner >= 0 {
		o := &b.stmts[owner]
		s.scope = o.scope
		if o.kind == defHead || o.kind == classHead {
			s.scope = o.opens
		}
	}
	switch k {
	case defHead, classHead:
		sk := functionScope
		if k == classHead {
			sk = classScope
		}
		s.opens = len(b.scopes)
		b.scopes = append(b.scopes, scope{kind: sk, parent: s.scope, runs: sk == classScope && b.scopes[s.scope].runs})
	case elifHead, elseHead:
		if prev, ok := b.lastHead[owner+1]; ok {
			pk := b.stmts[prev].kind
			s.ifChain = pk == ifHead || (pk == elifHead && b.stmts[prev].ifChain)
		}
	}
	b.stmts = append(b.stmts, s)
	if s.isHeader() {
		b.path = append(b.path, i)
		b.lastHead[owner+1] = i
	}
	return i
}

// next returns the index after the token at i, past its partner when it
// opens a bracket or an f-string.
func (p *parsed) next(i int) int {
	if m := p.toks[i].match; m > i {
		return m + 1
	}
	return i + 1
}

// text returns the token at i as written. Keywords are compared so: Python
// knows them by no other spelling.
func (p *parsed) text(i int) string {
	t := p.toks[i]
	return string(p.src[t.start:t.end])
}

// isOp reports whether the token at i is the operator s.
func (p *parsed) isOp(i int, s string) bool {
	if i < 0 || i >= len(p.toks) {
		return false
	}
	t := p.toks[i]
	return t.kind == op && string(p.src[t.start:t.end]) == s
}

// ident returns the identifier at i as Python knows it, normalized. Two
// identifiers are one name when these are equal.
func (p *parsed) ident(i int) string {
	if s, ok := p.names[i]; ok {
		return s
	}
	return p.text(i)
}

// isIdent reports whether the token at i is the identifier s.
func (p *parsed) isIdent(i int, s string) bool {
	return i >= 0 && i < len(p.toks) && p.toks[i].kind == name && p.ident(i) == s
}

// isName reports whether the token at i is the keyword s.
func (p *parsed) isName(i int, s string) bool {
	if i < 0 || i >= len(p.toks) {
		return false
	}
	t := p.toks[i]
	return t.kind == name && string(p.src[t.start:t.end]) == s
}

// opener reports whether the token at i opens a bracket or an f-string.
func (p *parsed) opener(i int) bool { return p.toks[i].match > i }

// closer reports whether the token at i closes a bracket or an f-string.
func (p *parsed) closer(i int) bool { m := p.toks[i].match; return m >= 0 && m < i }
