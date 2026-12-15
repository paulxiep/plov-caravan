package python

import (
	"bytes"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// kind is the class of a token.
type kind uint8

const (
	name    kind = iota + 1 // an identifier or a keyword
	number                  // a numeric literal
	str                     // a string or bytes literal that is not an f- or t-string
	fstart                  // the prefix and opening quote of an f- or t-string
	fend                    // the closing quote of an f- or t-string
	op                      // an operator, a delimiter or a bracket
	newline                 // the end of a logical line
)

// token is one token of a file. Offsets are bytes from the start of the
// file. Comments, whitespace and the literal text of an f- or t-string are
// not tokens; the expressions of its replacement fields are.
type token struct {
	kind       kind
	start, end int
	// prefix and quote are, for a str token, the length of its prefix and of
	// its quotes (1 or 3).
	prefix, quote int
	// match is, for a bracket and for the start and end of an f- or
	// t-string, the index of its partner; -1 for any other token.
	match int
}

// logical is one logical line: its tokens and its indentation.
type logical struct {
	first, end int // tokens [first, end); end is the line's newline token
	indent     int // the column of its first token, tabs to multiples of 8
}

// failure is a file that cannot be split into tokens: where, and why.
type failure struct {
	at     int
	reason string
}

// frameKind is what an open frame of the tokenizer is.
type frameKind uint8

const (
	bracketFrame frameKind = iota // ( [ {
	stringFrame                   // the literal text of an f- or t-string
	fieldFrame                    // a replacement field of an f- or t-string
)

// frame is one open bracket, f-string or replacement field.
type frame struct {
	kind frameKind
	at   int  // offset of the bracket, or of the opening quote
	tok  int  // index of the opening token
	ch   byte // the bracket, or the quote
	// triple and raw describe the f- or t-string the frame belongs to; for a
	// field, strAt is the offset of that string's opening quote.
	triple, raw bool
	strAt       int
	spec        bool // a field reading its format spec
}

// maxFrames bounds the open frames: at most MaxNesting brackets and fields,
// each of which may hold one f-string, and one f-string outside them all.
const maxFrames = 2*source.MaxNesting + 2

// lexer splits a file into tokens. Its frames are an explicit stack: it
// never recurses on the input, and every step advances.
type lexer struct {
	src  []byte
	pos  int
	keep bool // record tokens and lines; otherwise only check the file

	lexed
	count int // tokens emitted

	frames [maxFrames]frame
	depth  int // frames in use
	nest   int // bracket and field frames in use

	lineStart bool // at the start of a physical line
	indent    int  // the indentation of the current logical line
	lineToks  int  // tokens emitted in the current logical line

	bad *failure
}

// lexed is a file split into tokens and logical lines.
type lexed struct {
	toks  []token
	lines []logical
	// names holds, by token, each identifier that Python knows by another
	// spelling than the one written: it normalizes identifiers to NFKC.
	names    map[int]string
	sawWagon bool // an identifier is wagon
}

// lex splits src into tokens and logical lines. With keep false it records
// nothing and only reports whether the file can be split and whether it
// holds the name wagon; it then allocates nothing for ASCII names.
func lex(src []byte, keep bool) (lexed, *failure) {
	l := lexer{src: src, keep: keep, lineStart: true}
	l.run()
	return l.lexed, l.bad
}

var bom = []byte{0xEF, 0xBB, 0xBF}

func (l *lexer) run() {
	if bytes.HasPrefix(l.src, bom) {
		l.pos = len(bom)
	}
	for l.pos < len(l.src) && l.bad == nil {
		if l.depth > 0 {
			f := &l.frames[l.depth-1]
			if f.kind == stringFrame || (f.kind == fieldFrame && f.spec) {
				l.literal(f)
				continue
			}
		}
		l.code()
	}
	if l.bad != nil {
		return
	}
	if l.depth > 0 {
		f := l.frames[l.depth-1]
		switch f.kind {
		case bracketFrame:
			l.fail(f.at, source.UnclosedBracket)
		case stringFrame:
			l.fail(f.at, source.UnclosedString)
		default:
			l.fail(f.strAt, source.UnclosedString)
		}
		return
	}
	l.endLine()
}

func (l *lexer) fail(at int, reason string) {
	if l.bad == nil {
		l.bad = &failure{at: at, reason: reason}
	}
}

// emit records a token and returns its index.
func (l *lexer) emit(k kind, start, end int) int {
	i := l.count
	l.count++
	if k == name {
		l.name(i, l.src[start:end])
	}
	if l.keep {
		if l.lineToks == 0 {
			l.lines = append(l.lines, logical{first: i, indent: l.indent})
		}
		l.toks = append(l.toks, token{kind: k, start: start, end: end, match: -1})
	}
	l.lineToks++
	return i
}

// name reads the identifier of the name token i. Only one with a character
// outside ASCII can have another normalized spelling.
func (l *lexer) name(i int, written []byte) {
	ascii := true
	for _, c := range written {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		l.sawWagon = l.sawWagon || bytes.Equal(written, word)
		return
	}
	s := norm.NFKC.String(string(written))
	l.sawWagon = l.sawWagon || s == string(word)
	if l.keep && s != string(written) {
		if l.names == nil {
			l.names = map[int]string{}
		}
		l.names[i] = s
	}
}

// endLine closes the current logical line, if it has tokens.
func (l *lexer) endLine() {
	if l.lineToks == 0 {
		return
	}
	i := l.emit(newline, l.pos, l.pos)
	if l.keep {
		l.lines[len(l.lines)-1].end = i
	}
	l.lineToks = 0
}

// newlineAt returns the length of the line end at i: 2 for CRLF, 1 for LF or
// a lone CR, 0 for anything else.
func (l *lexer) newlineAt(i int) int {
	if i >= len(l.src) {
		return 0
	}
	switch l.src[i] {
	case '\n':
		return 1
	case '\r':
		if i+1 < len(l.src) && l.src[i+1] == '\n' {
			return 2
		}
		return 1
	}
	return 0
}

// escaped returns the offset after the backslash at i and the character it
// escapes, a line end counting as one character.
func (l *lexer) escaped(i int) int {
	if n := l.newlineAt(i + 1); n > 0 {
		return i + 1 + n
	}
	return min(i+2, len(l.src))
}

// code reads one token, or skips whitespace, outside literal text.
func (l *lexer) code() {
	if l.lineStart && l.depth == 0 && l.lineToks == 0 {
		l.measureIndent()
		return
	}
	src, i := l.src, l.pos
	c := src[i]
	switch {
	case c == ' ' || c == '\t' || c == '\f':
		l.pos++
	case c == '\n' || c == '\r':
		l.pos += l.newlineAt(i)
		l.lineStart = true
		if l.depth == 0 {
			l.endLine()
		}
	case c == '\\':
		if n := l.newlineAt(i + 1); n > 0 {
			l.pos += 1 + n
		} else if i+1 == len(src) {
			l.pos++
		} else {
			l.emit(op, i, i+1)
			l.pos++
		}
	case c == '#':
		for l.pos < len(src) && src[l.pos] != '\n' && src[l.pos] != '\r' {
			l.pos++
		}
	case c == '\'' || c == '"':
		l.str(i, 0)
	case isIdentStart(c):
		j := i + 1
		for j < len(src) && isIdent(src[j]) {
			j++
		}
		if j < len(src) && (src[j] == '\'' || src[j] == '"') && isPrefix(src[i:j]) {
			l.str(i, j-i)
			return
		}
		l.emit(name, i, j)
		l.pos = j
	case isDigit(c) || (c == '.' && i+1 < len(src) && isDigit(src[i+1])):
		l.pos = l.number(i)
		l.emit(number, i, l.pos)
	default:
		l.operator(i)
	}
}

// measureIndent reads the indentation at the start of a physical line.
func (l *lexer) measureIndent() {
	col := 0
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case ' ':
			col++
		case '\t':
			col = (col/8 + 1) * 8
		case '\f':
			col = 0
		default:
			l.indent, l.lineStart = col, false
			return
		}
		l.pos++
	}
	l.indent, l.lineStart = col, false
}

// number returns the end of the numeric literal at i.
func (l *lexer) number(i int) int {
	src := l.src
	if src[i] == '0' && i+1 < len(src) && strings.IndexByte("xXoObB", src[i+1]) >= 0 {
		i += 2
		for i < len(src) && (isHex(src[i]) || src[i] == '_') {
			i++
		}
		return i
	}
	digits := func() {
		for i < len(src) && (isDigit(src[i]) || src[i] == '_') {
			i++
		}
	}
	digits()
	if i < len(src) && src[i] == '.' {
		i++
		digits()
	}
	if i < len(src) && (src[i] == 'e' || src[i] == 'E') {
		j := i + 1
		if j < len(src) && (src[j] == '+' || src[j] == '-') {
			j++
		}
		if j < len(src) && isDigit(src[j]) {
			i = j
			digits()
		}
	}
	if i < len(src) && (src[i] == 'j' || src[i] == 'J') {
		i++
	}
	return i
}

// The operators, longest first within each length.
var (
	ops3 = []string{"**=", "//=", ">>=", "<<=", "..."}
	ops2 = []string{"->", ":=", "==", "!=", "<=", ">=", "**", "//", "<<", ">>",
		"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "@="}
)

// operator reads the operator, delimiter or bracket at i. A colon at the top
// of a replacement field starts its format spec, even before =. A byte that
// is none of them is a token of its own: a program that does not compile is
// read as its tokens.
func (l *lexer) operator(i int) {
	src := l.src
	if src[i] == ':' && l.depth > 0 && l.frames[l.depth-1].kind == fieldFrame {
		l.frames[l.depth-1].spec = true
		l.pos = i + 1
		return
	}
	for _, set := range [][]string{ops3, ops2} {
		for _, o := range set {
			if hasPrefixAt(src, i, o) {
				l.emit(op, i, i+len(o))
				l.pos = i + len(o)
				return
			}
		}
	}
	c := src[i]
	l.pos = i + 1
	switch c {
	case '(', '[', '{':
		l.open(bracketFrame, c, i)
	case ')', ']', '}':
		l.close(c, i)
	default:
		l.emit(op, i, i+1)
	}
}

// open pushes a bracket or a replacement field and emits its token.
func (l *lexer) open(k frameKind, c byte, at int) {
	l.nest++
	if l.nest > source.MaxNesting || l.depth == maxFrames {
		l.fail(at, source.TooDeep)
		return
	}
	f := frame{kind: k, at: at, ch: c, tok: l.emit(op, at, at+1)}
	if k == fieldFrame {
		s := l.frames[l.depth-1]
		f.triple, f.raw, f.strAt = s.triple, s.raw, s.strAt
	}
	l.frames[l.depth] = f
	l.depth++
}

// close pops the bracket or field that the closing bracket at i matches.
func (l *lexer) close(c byte, at int) {
	if l.depth == 0 {
		l.fail(at, source.UnopenedBracket)
		return
	}
	f := l.frames[l.depth-1]
	if f.kind == stringFrame || f.ch != opening(c) {
		l.fail(at, source.UnopenedBracket)
		return
	}
	l.depth--
	l.nest--
	l.pair(f.tok, l.emit(op, at, at+1))
}

// pair records two tokens as partners.
func (l *lexer) pair(a, b int) {
	if l.keep {
		l.toks[a].match, l.toks[b].match = b, a
	}
}

// str reads the string at start, whose prefix has plen bytes. An f- or
// t-string opens a frame; any other string is read to its end here.
func (l *lexer) str(start, plen int) {
	src := l.src
	q := start + plen
	ch := src[q]
	n := 1
	if q+2 < len(src) && src[q+1] == ch && src[q+2] == ch {
		n = 3
	}
	prefix := src[start:q]
	if hasLetter(prefix, 'f') || hasLetter(prefix, 't') {
		if l.depth == maxFrames {
			l.fail(q, source.TooDeep)
			return
		}
		tok := l.emit(fstart, start, q+n)
		l.frames[l.depth] = frame{kind: stringFrame, at: q, tok: tok, ch: ch, triple: n == 3,
			raw: hasLetter(prefix, 'r'), strAt: q}
		l.depth++
		l.pos = q + n
		return
	}
	i := q + n
	for {
		if i >= len(src) {
			l.fail(q, source.UnclosedString)
			return
		}
		c := src[i]
		switch {
		case c == '\\':
			i = l.escaped(i)
			continue
		case c == ch && n == 1:
			i++
		case c == ch && i+2 < len(src) && src[i+1] == ch && src[i+2] == ch:
			i += 3
		case (c == '\n' || c == '\r') && n == 1:
			l.fail(q, source.UnclosedString)
			return
		default:
			i++
			continue
		}
		break
	}
	t := l.emit(str, start, i)
	if l.keep {
		l.toks[t].prefix, l.toks[t].quote = plen, n
	}
	l.pos = i
}

// literal reads the literal text of an f- or t-string, or of a format spec,
// up to the next replacement field or its end.
func (l *lexer) literal(f *frame) {
	src, i := l.src, l.pos
	c := src[i]
	switch {
	case c == '\\':
		switch {
		case !f.raw && i+2 < len(src) && src[i+1] == 'N' && src[i+2] == '{':
			l.pos = l.namedEscape(i + 3)
		case i+1 < len(src) && (src[i+1] == '{' || src[i+1] == '}'):
			l.pos = i + 1
		default:
			l.pos = l.escaped(i)
		}
	case c == '{':
		if i+1 < len(src) && src[i+1] == '{' {
			l.pos = i + 2
			return
		}
		l.pos = i + 1
		l.open(fieldFrame, '{', i)
	case c == '}':
		if f.kind == fieldFrame {
			l.pos = i + 1
			l.depth--
			l.nest--
			l.pair(f.tok, l.emit(op, i, i+1))
			return
		}
		if i+1 < len(src) && src[i+1] == '}' {
			l.pos = i + 2
			return
		}
		l.pos = i + 1
	case (c == '\n' || c == '\r') && !f.triple:
		l.fail(f.strAt, source.UnclosedString)
	case c == f.ch && f.kind == stringFrame:
		n := 1
		if f.triple {
			if i+2 >= len(src) || src[i+1] != c || src[i+2] != c {
				l.pos = i + 1
				return
			}
			n = 3
		}
		l.pos = i + n
		l.depth--
		l.pair(f.tok, l.emit(fend, i, i+n))
	default:
		l.pos = i + 1
	}
}

// namedEscape returns the offset after the \N{…} escape whose name starts at
// i. Without a closing brace on the line it stops where the search stopped,
// so no byte is read twice.
func (l *lexer) namedEscape(i int) int {
	for i < len(l.src) {
		switch l.src[i] {
		case '}':
			return i + 1
		case '\n', '\r', '\'', '"':
			return i
		}
		i++
	}
	return i
}

// isPrefix reports whether p is a string prefix: r, u, b, f, t, or rb, rf
// or rt in either order, in any case.
func isPrefix(p []byte) bool {
	switch len(p) {
	case 1:
		return strings.IndexByte("rubft", p[0]|0x20) >= 0
	case 2:
		a, b := p[0]|0x20, p[1]|0x20
		if a == 'r' {
			a, b = b, a
		}
		return b == 'r' && strings.IndexByte("bft", a) >= 0
	}
	return false
}

// hasLetter reports whether the ASCII letter c, in either case, is in p.
func hasLetter(p []byte, c byte) bool {
	for _, x := range p {
		if x|0x20 == c {
			return true
		}
	}
	return false
}

// hasPrefixAt reports whether src holds s at offset i.
func hasPrefixAt(src []byte, i int, s string) bool {
	if len(src)-i < len(s) {
		return false
	}
	for k := 0; k < len(s); k++ {
		if src[i+k] != s[k] {
			return false
		}
	}
	return true
}

// opening returns the opening bracket of the closing bracket c.
func opening(c byte) byte {
	switch c {
	case ')':
		return '('
	case ']':
		return '['
	}
	return '{'
}

// A byte of 0x80 or more is part of an identifier: a file that is not UTF-8
// is not refused for that.
func isIdentStart(c byte) bool {
	return c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z') || c >= 0x80
}

func isIdent(c byte) bool { return isIdentStart(c) || isDigit(c) }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool { return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'f') }
