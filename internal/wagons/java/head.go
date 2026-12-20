package java

import (
	"bytes"
	"unicode"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// generatedPackage is the package a generated Java file's annotation comes
// from. The annotation's name is this, a dot, and Wagon or Caller.
const generatedPackage = "caravan.rpc.generated"

// argumentCount is the number of strings in the annotation's array.
const argumentCount = 5

// failure is a head that cannot be read to its end: where, and why.
type failure struct {
	at     int
	reason string
}

// call is a generated Java file's annotation, read as far as the grammar goes.
type call struct {
	role source.Role
	at   int // the byte offset of the annotation's @
	// fault is the first fault of the call, left to right, or noFault; arg is
	// the argument it is about, for the faults that are about one.
	fault fault
	arg   int
	// values are the five arguments, when there is no fault.
	values [argumentCount]string
}

// fault is what is wrong with a call.
type fault uint8

const (
	noFault         fault = iota
	faultShape            // not five arguments, or a missing {, } or )
	faultNotLiteral       // an argument that is not one string literal
	faultEscape           // a string with an escape that cannot be read, or bytes that are not UTF-8
)

// mentionOf returns the byte offset of the first place in data that holds the
// generated package's name and the dot after it, or -1. The bytes alone decide.
func mentionOf(data []byte) int {
	return bytes.Index(data, []byte(generatedPackage+"."))
}

type tokKind uint8

const (
	// tokStop is what is read once reading has ended: a failure was found, or
	// the head was found unreadable.
	tokStop tokKind = iota
	tokEOF
	tokIdent
	tokString
	tokTextBlock
	tokUnicode // the two bytes \u
	tokAt
	tokSemi
	tokDot
	tokComma
	tokLParen
	tokRParen
	tokLBrace
	tokRBrace
	tokOther
)

type token struct {
	kind tokKind
	at   int
	// raw is an identifier's bytes, or the bytes of a string between its
	// quotation marks.
	raw []byte
}

// reader reads the head of a Java file. The first thing it meets that ends
// the reading decides: an unclosed comment or string (bad), or a \u in a
// comment or outside a string argument (rejected), which Java translates
// before it reads tokens, so that the head cannot be read as written.
type reader struct {
	data     []byte
	at       int
	bad      *failure
	rejected bool
}

// readHead reads the head of data by the grammar of wire/wagons.md. It returns
// the marker when the head matches up to the annotation's opening
// parenthesis; nil and no failure when it does not; and a failure when a
// string or block comment opened on the way is not closed.
func readHead(data []byte) (*call, *failure) {
	r := &reader{data: data}
	c := r.head()
	switch {
	case r.bad != nil:
		return nil, r.bad
	case r.rejected:
		return nil, nil
	}
	return c, nil
}

func (r *reader) head() *call {
	if bytes.HasPrefix(r.data, []byte("\xef\xbb\xbf")) {
		r.at = 3
	}
	// "package" QNAME ";"
	if t := r.next(); t.kind != tokIdent || string(t.raw) != "package" {
		return nil
	}
	for {
		if t := r.next(); t.kind != tokIdent || isKeyword(string(t.raw)) {
			return nil
		}
		switch r.next().kind {
		case tokDot:
			continue
		case tokSemi:
		default:
			return nil
		}
		break
	}
	// "@" "caravan.rpc.generated." ("Wagon" | "Caller") "("
	at := r.next()
	if at.kind != tokAt {
		return nil
	}
	r.skip()
	if r.stopped() {
		return nil
	}
	prefix := []byte(generatedPackage + ".")
	if !bytes.HasPrefix(r.data[r.at:], prefix) {
		return nil
	}
	r.at += len(prefix)
	c := &call{at: at.at}
	switch {
	case r.word("Wagon"):
		c.role = source.Declares
	case r.word("Caller"):
		c.role = source.Calls
	default:
		return nil
	}
	if r.next().kind != tokLParen {
		return nil
	}
	r.arguments(c)
	return c
}

// word consumes w when it stands at the reader's place and no identifier
// character follows it.
func (r *reader) word(w string) bool {
	rest := r.data[r.at:]
	if !bytes.HasPrefix(rest, []byte(w)) {
		return false
	}
	if after := rest[len(w):]; len(after) > 0 {
		if ch, n := utf8.DecodeRune(after); !(ch == utf8.RuneError && n <= 1) && isIdentPart(ch) {
			return false
		}
	}
	r.at += len(w)
	return true
}

// arguments reads the annotation's array, from just after "(" through ")",
// and records the first fault in c. Nothing after the first fault is read.
func (r *reader) arguments(c *call) {
	failed := func(f fault, arg int) { c.fault, c.arg = f, arg }
	if r.structural().kind != tokLBrace {
		failed(faultShape, 0)
		return
	}
	for i := 0; i < argumentCount; i++ {
		t := r.next()
		switch t.kind {
		case tokString:
			s := decode(t.raw)
			if !s.valid {
				failed(faultEscape, i)
				return
			}
			c.values[i] = s.value
		case tokComma, tokRBrace, tokRParen, tokSemi, tokEOF, tokStop:
			failed(faultShape, i)
			return
		default:
			// A text block, a name, a number, a \u escape, another array.
			failed(faultNotLiteral, i)
			return
		}
		switch r.structural().kind {
		case tokComma:
		case tokRBrace:
			if i < argumentCount-1 {
				failed(faultShape, i)
				return
			}
			r.closing(c)
			return
		case tokRParen, tokSemi, tokEOF, tokStop:
			failed(faultShape, i)
			return
		default:
			// A + or a . after a string: the argument is an expression.
			failed(faultNotLiteral, i)
			return
		}
	}
	// A comma after the fifth argument, then "}".
	if r.structural().kind != tokRBrace {
		failed(faultShape, argumentCount)
		return
	}
	r.closing(c)
}

// closing reads the ")" after the array.
func (r *reader) closing(c *call) {
	if r.structural().kind != tokRParen {
		c.fault, c.arg = faultShape, argumentCount
	}
}

// structural reads a token where the grammar has punctuation. A \u there
// makes the head unreadable.
func (r *reader) structural() token {
	t := r.next()
	if t.kind == tokUnicode {
		r.rejected = true
		t.kind = tokStop
	}
	return t
}

func (r *reader) stopped() bool { return r.bad != nil || r.rejected }

// skip passes Java white space and comments. A closed comment that holds the
// bytes \u makes the head unreadable; an unclosed one is a failure.
func (r *reader) skip() {
	for r.at < len(r.data) && !r.stopped() {
		switch c := r.data[r.at]; {
		case c == ' ' || c == '\t' || c == '\f' || c == '\n' || c == '\r':
			r.at++
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '/':
			end := r.at + 2
			for end < len(r.data) && r.data[end] != '\n' && r.data[end] != '\r' {
				end++
			}
			r.passed(end)
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '*':
			n := bytes.Index(r.data[r.at+2:], []byte("*/"))
			if n < 0 {
				r.bad = &failure{at: r.at, reason: source.UnclosedComment}
				return
			}
			r.passed(r.at + 2 + n + 2)
		default:
			return
		}
	}
}

// passed moves past a comment that ends at end.
func (r *reader) passed(end int) {
	if bytes.Contains(r.data[r.at:end], []byte(`\u`)) {
		r.rejected = true
	}
	r.at = end
}

// next reads the next token, white space and comments first.
func (r *reader) next() token {
	r.skip()
	if r.stopped() {
		return token{kind: tokStop, at: r.at}
	}
	if r.at >= len(r.data) {
		return token{kind: tokEOF, at: r.at}
	}
	start := r.at
	one := func(k tokKind) token {
		r.at++
		return token{kind: k, at: start}
	}
	switch r.data[start] {
	case '@':
		return one(tokAt)
	case ';':
		return one(tokSemi)
	case '.':
		return one(tokDot)
	case ',':
		return one(tokComma)
	case '(':
		return one(tokLParen)
	case ')':
		return one(tokRParen)
	case '{':
		return one(tokLBrace)
	case '}':
		return one(tokRBrace)
	case '"':
		if bytes.HasPrefix(r.data[start:], []byte(`"""`)) {
			r.at += 3
			return token{kind: tokTextBlock, at: start}
		}
		end, ok := scanString(r.data, start)
		if !ok {
			r.bad = &failure{at: start, reason: source.UnclosedString}
			return token{kind: tokStop, at: start}
		}
		r.at = end
		return token{kind: tokString, at: start, raw: r.data[start+1 : end-1]}
	case '\\':
		if start+1 < len(r.data) && r.data[start+1] == 'u' {
			r.at += 2
			return token{kind: tokUnicode, at: start}
		}
		return one(tokOther)
	}
	ch, size := utf8.DecodeRune(r.data[start:])
	if !(ch == utf8.RuneError && size <= 1) && isIdentStart(ch) {
		i := start + size
		for i < len(r.data) {
			rn, n := utf8.DecodeRune(r.data[i:])
			if (rn == utf8.RuneError && n <= 1) || !isIdentPart(rn) {
				break
			}
			i += n
		}
		r.at = i
		return token{kind: tokIdent, at: start, raw: r.data[start:i]}
	}
	r.at += max(size, 1)
	return token{kind: tokOther, at: start}
}

// isIdentStart is Java's rule for the first character of an identifier: a
// letter, a currency symbol, a connecting punctuation mark or a letter number.
func isIdentStart(r rune) bool {
	if r < utf8.RuneSelf {
		return r == '$' || r == '_' || (r|0x20 >= 'a' && r|0x20 <= 'z')
	}
	return unicode.IsLetter(r) || unicode.In(r, unicode.Nl, unicode.Sc, unicode.Pc)
}

// isIdentPart is Java's rule for the rest of an identifier: what may start one,
// a digit, a combining mark, or an ignorable control or format character.
func isIdentPart(r rune) bool {
	switch {
	case r < utf8.RuneSelf:
		return isIdentStart(r) || (r >= '0' && r <= '9') || r <= 8 || (r >= 0x0e && r <= 0x1b) || r == 0x7f
	case r >= 0x80 && r <= 0x9f:
		return true
	}
	return isIdentStart(r) || unicode.In(r, unicode.Nd, unicode.Mn, unicode.Mc, unicode.Cf)
}

// isKeyword reports whether s may not be an identifier: a keyword of the
// language (JLS 3.9, "_" included) or the literals true, false and null.
func isKeyword(s string) bool {
	switch s {
	case "abstract", "continue", "for", "new", "switch", "assert", "default", "if", "package", "synchronized",
		"boolean", "do", "goto", "private", "this", "break", "double", "implements", "protected", "throw",
		"byte", "else", "import", "public", "throws", "case", "enum", "instanceof", "return", "transient",
		"catch", "extends", "int", "short", "try", "char", "final", "interface", "static", "void",
		"class", "finally", "long", "strictfp", "volatile", "const", "float", "native", "super", "while",
		"_", "true", "false", "null":
		return true
	}
	return false
}
