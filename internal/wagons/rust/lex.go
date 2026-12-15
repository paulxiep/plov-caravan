package rust

import (
	"bytes"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// kind is the class of a token.
type kind uint8

const (
	word     kind = iota + 1 // an identifier or a keyword; raw marks r#
	lifetime                 // 'a
	punct                    // one byte of punctuation
	open                     // ( [ {
	shut                     // ) ] }
	literal                  // a string, a character, a byte or a number
)

// litKind is the class of a literal.
type litKind uint8

const (
	litOther  litKind = iota // a number, a character or a byte
	litStr                   // "…"
	litRawStr                // r"…", r#"…"#
	litBytes                 // b"…", br"…", c"…", cr"…"
)

// token is one token of a file. Offsets are bytes from the start of the
// file. Comments and whitespace are not tokens.
type token struct {
	kind       kind
	lit        litKind
	raw        bool // an identifier written r#name
	suffixed   bool // a string literal with a suffix after its closing quote
	start, end int
	// quote and unquote are the offsets of a string literal's opening and
	// closing quotes.
	quote, unquote int
	// pair is, for a bracket, the index of the bracket that matches it.
	pair int
}

// failure is a file that cannot be split into tokens: where, and why.
type failure struct {
	at     int
	reason string
}

var byteOrderMark = []byte("\xef\xbb\xbf")

// lexer splits a file into tokens. Matched brackets are found on an explicit
// stack, at most source.MaxNesting deep.
type lexer struct {
	data  []byte
	toks  []token
	stack []int
}

// lex splits data into tokens, or reports the first reason it cannot. It
// reads each byte a bounded number of times and never recurses.
func lex(data []byte) ([]token, *failure) {
	l := &lexer{data: data}
	i := 0
	if bytes.HasPrefix(data, byteOrderMark) {
		i = len(byteOrderMark)
	}
	i = shebang(data, i)
	for i < len(data) {
		next, f := l.step(i)
		if f != nil {
			return nil, f
		}
		i = next
	}
	if len(l.stack) > 0 {
		return nil, &failure{l.toks[l.stack[len(l.stack)-1]].start, source.UnclosedBracket}
	}
	return l.toks, nil
}

// step reads the token or the space at i and returns the offset after it,
// always greater than i.
func (l *lexer) step(i int) (int, *failure) {
	d := l.data
	c := d[i]
	switch {
	case isSpace(c):
		return i + 1, nil
	case c == '/' && at(d, i+1) == '/':
		return lineEnd(d, i), nil
	case c == '/' && at(d, i+1) == '*':
		return blockComment(d, i)
	case c == '"':
		return l.escaped(i, i, litStr)
	case c == '\'':
		return l.quoted(i, i, true)
	case isDigit(c):
		return l.add(token{kind: literal, start: i, end: number(d, i)}), nil
	case isIdentStart(c):
		return l.word(i)
	case c == '(' || c == '[' || c == '{':
		return l.open(i)
	case c == ')' || c == ']' || c == '}':
		return l.shut(i)
	}
	return l.add(token{kind: punct, start: i, end: i + 1}), nil
}

// add appends t and returns the offset after it.
func (l *lexer) add(t token) int {
	l.toks = append(l.toks, t)
	return t.end
}

// word reads an identifier, a raw identifier, or a literal with a prefix
// (r"…", b"…", br#"…"#, c"…", b'…').
func (l *lexer) word(i int) (int, *failure) {
	d := l.data
	j := identEnd(d, i)
	w := ""
	if j-i <= 2 {
		w = string(d[i:j])
	}
	switch {
	case (w == "r" || w == "br" || w == "cr") && (at(d, j) == '"' || at(d, j) == '#'):
		h := j
		for at(d, h) == '#' {
			h++
		}
		if at(d, h) == '"' {
			lk := litBytes
			if w == "r" {
				lk = litRawStr
			}
			return l.rawString(i, h, h-j, lk)
		}
		if w == "r" && h == j+1 && isIdentStart(at(d, h)) {
			return l.add(token{kind: word, raw: true, start: i, end: identEnd(d, h)}), nil
		}
	case (w == "b" || w == "c") && at(d, j) == '"':
		return l.escaped(i, j, litBytes)
	case w == "b" && at(d, j) == '\'':
		return l.quoted(i, j, false)
	}
	return l.add(token{kind: word, start: i, end: j}), nil
}

// escaped reads a string with escapes whose token starts at start and whose
// opening quote is at q.
func (l *lexer) escaped(start, q int, lk litKind) (int, *failure) {
	d := l.data
	for j := q + 1; j < len(d); j++ {
		switch d[j] {
		case '\\':
			j++
		case '"':
			return l.str(start, q, j, j+1, lk), nil
		}
	}
	return 0, &failure{q, source.UnclosedString}
}

// rawString reads a raw string opened by hashes '#' and the quote at q.
func (l *lexer) rawString(start, q, hashes int, lk litKind) (int, *failure) {
	d := l.data
	j := q + 1
	for j < len(d) {
		if d[j] != '"' {
			j++
			continue
		}
		k := j + 1
		for k < len(d) && k-j-1 < hashes && d[k] == '#' {
			k++
		}
		if k-j-1 == hashes {
			return l.str(start, q, j, k, lk), nil
		}
		j = k
	}
	return 0, &failure{q, source.UnclosedString}
}

// str adds a string literal whose closing quote is at unquote and whose
// closing hashes, if any, end before after, with the suffix that follows, and
// returns the offset after it.
func (l *lexer) str(start, quote, unquote, after int, lk litKind) int {
	d := l.data
	end := after
	suffixed := false
	if isIdentStart(at(d, end)) {
		end = identEnd(d, end)
		suffixed = true
	}
	return l.add(token{kind: literal, lit: lk, start: start, end: end, quote: quote, unquote: unquote, suffixed: suffixed})
}

// quoted reads a character or byte literal, or with lifetimeOK a lifetime,
// starting at start with its quote at q.
func (l *lexer) quoted(start, q int, lifetimeOK bool) (int, *failure) {
	d := l.data
	j := q + 1
	if at(d, j) == '\\' {
		for k := j + 2; k < len(d) && d[k] != '\n'; k++ {
			if d[k] == '\'' {
				return l.add(token{kind: literal, start: start, end: k + 1}), nil
			}
		}
		return 0, &failure{q, source.UnclosedString}
	}
	if j < len(d) {
		_, size := utf8.DecodeRune(d[j:])
		if at(d, j+size) == '\'' {
			return l.add(token{kind: literal, start: start, end: j + size + 1}), nil
		}
	}
	if lifetimeOK && isIdentStart(at(d, j)) {
		e := identEnd(d, j)
		if e == j+1 && d[j] == 'r' && at(d, e) == '#' && isIdentStart(at(d, e+1)) {
			e = identEnd(d, e+1)
		}
		return l.add(token{kind: lifetime, start: start, end: e}), nil
	}
	return 0, &failure{q, source.UnclosedString}
}

// open adds an opening bracket, refusing one past the nesting limit.
func (l *lexer) open(i int) (int, *failure) {
	if len(l.stack) >= source.MaxNesting {
		return 0, &failure{i, source.TooDeep}
	}
	l.stack = append(l.stack, len(l.toks))
	return l.add(token{kind: open, start: i, end: i + 1}), nil
}

// shut adds a closing bracket and pairs it with its opening one. A closing
// bracket that matches a bracket further down the stack leaves the one on
// top unclosed; one that matches none has no opening.
func (l *lexer) shut(i int) (int, *failure) {
	c := l.data[i]
	n := len(l.stack)
	if n == 0 {
		return 0, &failure{i, source.UnopenedBracket}
	}
	top := l.stack[n-1]
	if !pairs(l.data[l.toks[top].start], c) {
		for k := n - 2; k >= 0; k-- {
			if pairs(l.data[l.toks[l.stack[k]].start], c) {
				return 0, &failure{l.toks[top].start, source.UnclosedBracket}
			}
		}
		return 0, &failure{i, source.UnopenedBracket}
	}
	l.stack = l.stack[:n-1]
	l.toks[top].pair = len(l.toks)
	return l.add(token{kind: shut, start: i, end: i + 1, pair: top}), nil
}

func pairs(o, c byte) bool {
	return o == '(' && c == ')' || o == '[' && c == ']' || o == '{' && c == '}'
}

// shebang returns the offset after a first line that starts "#!" and is not
// an inner attribute, or i when there is none.
func shebang(d []byte, i int) int {
	if at(d, i) != '#' || at(d, i+1) != '!' {
		return i
	}
	j := i + 2
	for j < len(d) {
		switch {
		case isSpace(d[j]):
			j++
		case d[j] == '/' && at(d, j+1) == '/':
			j = lineEnd(d, j)
		case d[j] == '/' && at(d, j+1) == '*':
			e, f := blockComment(d, j)
			if f != nil {
				return i
			}
			j = e
		default:
			if d[j] == '[' {
				return i
			}
			return lineEnd(d, i)
		}
	}
	return lineEnd(d, i)
}

// blockComment returns the offset after the comment opened at i; block
// comments nest.
func blockComment(d []byte, i int) (int, *failure) {
	depth := 1
	for j := i + 2; j < len(d); {
		switch {
		case d[j] == '/' && at(d, j+1) == '*':
			depth++
			j += 2
		case d[j] == '*' && at(d, j+1) == '/':
			depth--
			j += 2
			if depth == 0 {
				return j, nil
			}
		default:
			j++
		}
	}
	return 0, &failure{i, source.UnclosedComment}
}

// lineEnd returns the offset of the line feed that ends the line holding i,
// or the end of d.
func lineEnd(d []byte, i int) int {
	if k := bytes.IndexByte(d[i:], '\n'); k >= 0 {
		return i + k
	}
	return len(d)
}

// number returns the offset after the number at i: 1..2 is a number, two dots
// and a number; 1.5e-3 and 0xff_u8 are one number each.
func number(d []byte, i int) int {
	j := i + 1
	if d[i] == '0' && (at(d, j) == 'x' || at(d, j) == 'o' || at(d, j) == 'b') {
		return identEnd(d, j)
	}
	j = digits(d, j)
	if at(d, j) == '.' && isDigit(at(d, j+1)) {
		j = digits(d, j+1)
	}
	if at(d, j) == 'e' || at(d, j) == 'E' {
		k := j + 1
		if at(d, k) == '+' || at(d, k) == '-' {
			k++
		}
		if isDigit(at(d, k)) {
			j = digits(d, k)
		}
	}
	if isIdentContinue(at(d, j)) {
		j = identEnd(d, j)
	}
	return j
}

func digits(d []byte, j int) int {
	for isDigit(at(d, j)) || at(d, j) == '_' {
		j++
	}
	return j
}

// identEnd returns the offset after the identifier characters from i.
func identEnd(d []byte, i int) int {
	for i < len(d) && isIdentContinue(d[i]) {
		i++
	}
	return i
}

// at returns d[i], or 0 past either end.
func at(d []byte, i int) byte {
	if i < 0 || i >= len(d) {
		return 0
	}
	return d[i]
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// isIdentStart reports whether c starts an identifier. A byte of 0x80 or
// more outside a string or comment is an identifier byte.
func isIdentStart(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '_' || c >= 0x80
}

func isIdentContinue(c byte) bool { return isIdentStart(c) || isDigit(c) }
