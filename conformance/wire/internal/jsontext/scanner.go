// Package jsontext reads the tokens of one JSON text (RFC 8259). It keeps
// what encoding/json erases or replaces: where each token stands, every
// member name, and whether a string holds half of a surrogate pair. Its
// callers decide what those mean: the wire codec refuses a message for them,
// the description reader reports them as diagnostics.
package jsontext

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxDepth is how many arrays and objects may be open at once. Both published
// formats, wire/wire-v2.md and wire/interface.md, set this limit.
const MaxDepth = 256

// Kind is the kind of a token.
type Kind uint8

const (
	ObjectOpen Kind = iota + 1
	ObjectClose
	ArrayOpen
	ArrayClose
	Colon
	Comma
	Name // a string that names a member
	String
	Number
	True
	False
	Null
)

// Token is one lexical token, text[Start:End]. Between two consecutive tokens
// there is only JSON whitespace.
type Token struct {
	Kind       Kind
	Start, End int
	Escaped    bool // Name or String: written with an escape
	Lone       bool // Name or String: holds half of a surrogate pair
}

// Fault is the first place where a text is not one JSON text, or opens more
// than MaxDepth arrays and objects.
type Fault struct {
	At   int // byte offset
	ends bool
	what string
}

// In says what is wrong, calling the text by the given name ("the file").
func (f *Fault) In(text string) string {
	if f.ends {
		return text + " ends " + f.what
	}
	return f.what
}

// expectation is what the grammar allows next.
type expectation uint8

const (
	value expectation = iota
	valueOrClose
	name
	nameOrClose
	colon
	commaOrClose
	end
)

// Scanner reads a text token by token. It is not recursive: the open arrays
// and objects are kept in a fixed array.
type Scanner struct {
	text  string
	pos   int
	next  expectation
	depth int
	open  [MaxDepth]Kind // ObjectOpen or ArrayOpen, outermost first
	fault *Fault
}

// NewScanner reads text from the byte offset start. The text must be valid
// UTF-8.
func NewScanner(text string, start int) *Scanner {
	return &Scanner{text: text, pos: start}
}

// Fault is what stopped Next, or nil at the end of a whole JSON text.
func (s *Scanner) Fault() *Fault { return s.fault }

// Depth is the number of arrays and objects open after the last token.
func (s *Scanner) Depth() int { return s.depth }

// Next returns the next token; false at the end of the text and at a fault.
func (s *Scanner) Next() (Token, bool) {
	if s.fault != nil {
		return Token{}, false
	}
	s.skipSpace()
	var c byte // 0, which no token starts with, at the end of the text
	if s.pos < len(s.text) {
		c = s.text[s.pos]
	}
	switch s.next {
	case valueOrClose:
		if c == ']' {
			return s.close(ArrayClose)
		}
		return s.value(c)
	case value:
		return s.value(c)
	case nameOrClose:
		if c == '}' {
			return s.close(ObjectClose)
		}
		return s.name(c)
	case name:
		return s.name(c)
	case colon:
		if c != ':' {
			return s.fail(s.pos, "a colon expected after the key")
		}
		return s.token(Colon, s.pos+1, value)
	case commaOrClose:
		return s.commaOrClose(c)
	default:
		if s.pos < len(s.text) {
			return s.fail(s.pos, "content after the JSON value")
		}
		return Token{}, false
	}
}

func (s *Scanner) fail(at int, what string) (Token, bool) {
	s.fault = &Fault{At: at, what: what}
	return Token{}, false
}

func (s *Scanner) failEnd(at int, what string) (Token, bool) {
	s.fault = &Fault{At: at, ends: true, what: what}
	return Token{}, false
}

func (s *Scanner) skipSpace() {
	for s.pos < len(s.text) {
		switch s.text[s.pos] {
		case ' ', '\t', '\n', '\r':
			s.pos++
		default:
			return
		}
	}
}

func (s *Scanner) token(k Kind, to int, next expectation) (Token, bool) {
	t := Token{Kind: k, Start: s.pos, End: to}
	s.pos, s.next = to, next
	return t, true
}

// afterValue is what may follow a value at the current depth.
func (s *Scanner) afterValue() expectation {
	if s.depth == 0 {
		return end
	}
	return commaOrClose
}

func (s *Scanner) close(k Kind) (Token, bool) {
	s.depth--
	return s.token(k, s.pos+1, s.afterValue())
}

func (s *Scanner) commaOrClose(c byte) (Token, bool) {
	ended := s.pos == len(s.text)
	if s.open[s.depth-1] == ObjectOpen {
		switch {
		case c == ',':
			return s.token(Comma, s.pos+1, name)
		case c == '}':
			return s.close(ObjectClose)
		case ended:
			return s.failEnd(s.pos, "inside an object")
		}
		return s.fail(s.pos, "a comma or '}' expected")
	}
	switch {
	case c == ',':
		return s.token(Comma, s.pos+1, value)
	case c == ']':
		return s.close(ArrayClose)
	case ended:
		return s.failEnd(s.pos, "inside a list")
	}
	return s.fail(s.pos, "a comma or ']' expected")
}

func (s *Scanner) name(c byte) (Token, bool) {
	if c != '"' {
		return s.fail(s.pos, "a key (a string) expected")
	}
	return s.string(Name, colon)
}

func (s *Scanner) value(c byte) (Token, bool) {
	switch {
	case c == '{':
		return s.container(ObjectOpen, nameOrClose)
	case c == '[':
		return s.container(ArrayOpen, valueOrClose)
	case c == '"':
		return s.string(String, s.afterValue())
	case c == '-' || isDigit(c):
		return s.number()
	case s.pos == len(s.text):
		return s.failEnd(s.pos, "where a value belongs")
	}
	rest := s.text[s.pos:]
	switch {
	case strings.HasPrefix(rest, "true"):
		return s.token(True, s.pos+len("true"), s.afterValue())
	case strings.HasPrefix(rest, "false"):
		return s.token(False, s.pos+len("false"), s.afterValue())
	case strings.HasPrefix(rest, "null"):
		return s.token(Null, s.pos+len("null"), s.afterValue())
	}
	return s.fail(s.pos, "an unexpected character where a value belongs")
}

func (s *Scanner) container(k Kind, next expectation) (Token, bool) {
	if s.depth == MaxDepth {
		return s.fail(s.pos, "arrays and objects nested deeper than 256")
	}
	s.open[s.depth] = k
	s.depth++
	return s.token(k, s.pos+1, next)
}

func (s *Scanner) string(k Kind, next expectation) (Token, bool) {
	escaped, lone := false, false
	for i := s.pos + 1; i < len(s.text); {
		switch c := s.text[i]; {
		case c == '"':
			t, _ := s.token(k, i+1, next)
			t.Escaped, t.Lone = escaped, lone
			return t, true
		case c < 0x20:
			return s.fail(i, "a control character written raw in a string")
		case c == '\\':
			e, fault := readEscape(s.text, i)
			if fault != nil {
				s.fault = fault
				return Token{}, false
			}
			escaped, lone = true, lone || e.lone
			i += e.size
		default:
			i++
		}
	}
	return s.failEnd(len(s.text), "inside a string")
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digits is the offset after the digits at text[i:].
func digits(text string, i int) int {
	for i < len(text) && isDigit(text[i]) {
		i++
	}
	return i
}

func (s *Scanner) number() (Token, bool) {
	text, i := s.text, s.pos
	if text[i] == '-' {
		i++
	}
	first := i
	if i = digits(text, i); i == first {
		return s.fail(i, "a digit expected in a number")
	}
	if text[first] == '0' {
		i = first + 1 // a leading zero stands alone
	}
	if i < len(text) && text[i] == '.' {
		i++
		fraction := i
		if i = digits(text, i); i == fraction {
			return s.fail(i, "a digit expected after the decimal point")
		}
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		i++
		if i < len(text) && (text[i] == '+' || text[i] == '-') {
			i++
		}
		exponent := i
		if i = digits(text, i); i == exponent {
			return s.fail(i, "a digit expected in the exponent")
		}
	}
	return s.token(Number, i, s.afterValue())
}

// escape is one character written as an escape, or half of a surrogate pair
// (lone), for which r is U+FFFD.
type escape struct {
	r    rune
	size int // bytes of the text
	lone bool
}

var shortEscapes = [256]rune{
	'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t',
}

// readEscape reads the escape whose backslash is text[at].
func readEscape(text string, at int) (escape, *Fault) {
	if at+1 >= len(text) {
		return escape{}, &Fault{At: at, ends: true, what: "inside an escape"}
	}
	if text[at+1] != 'u' {
		r := shortEscapes[text[at+1]]
		if r == 0 {
			return escape{}, &Fault{At: at, what: "an unknown escape"}
		}
		return escape{r: r, size: 2}, nil
	}
	r, ok := hex4(text, at+2)
	if !ok {
		return escape{}, &Fault{At: at, what: "a \\u escape without four hexadecimal digits"}
	}
	if !utf16.IsSurrogate(r) {
		return escape{r: r, size: 6}, nil
	}
	// One character only when a high half is followed at once by a low one.
	if strings.HasPrefix(text[at+6:], `\u`) {
		if low, ok := hex4(text, at+8); ok {
			if pair := utf16.DecodeRune(r, low); pair != utf8.RuneError {
				return escape{r: pair, size: 12}, nil
			}
		}
	}
	return escape{r: utf8.RuneError, size: 6, lone: true}, nil
}

// hex4 reads four hexadecimal digits at text[at:].
func hex4(text string, at int) (rune, bool) {
	if at+4 > len(text) {
		return 0, false
	}
	var r rune
	for _, c := range []byte(text[at : at+4]) {
		switch {
		case isDigit(c):
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// Text is the decoded value of a Name or String token. Each half of a
// surrogate pair reads as U+FFFD; the token's Lone says that there is one.
func (s *Scanner) Text(t Token) string {
	inner := s.text[t.Start+1 : t.End-1]
	if !t.Escaped {
		return inner
	}
	var b strings.Builder
	b.Grow(len(inner))
	for inner != "" {
		plain := strings.IndexByte(inner, '\\')
		if plain < 0 {
			b.WriteString(inner)
			break
		}
		b.WriteString(inner[:plain])
		e, _ := readEscape(inner, plain) // Next has read it already
		b.WriteRune(e.r)
		inner = inner[plain+e.size:]
	}
	return b.String()
}
