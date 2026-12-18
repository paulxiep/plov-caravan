package golang

import (
	"bytes"
	"unicode"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// generatedPackage is the import path a generated Go file imports its marker
// helpers from.
const generatedPackage = "github.com/paulxiep/caravan/rpc/go/generated"

// argumentCount is the number of arguments of the marker's call.
const argumentCount = 5

// failure is a head that cannot be read to its end: where, and why.
type failure struct {
	at     int
	reason string
}

// call is a generated Go file's marker, read as far as the grammar goes.
type call struct {
	role source.Role
	at   int // the byte offset of the marker's var keyword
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
	faultShape            // the call is not five arguments, or its statement does not end as the grammar says
	faultNotLiteral       // the argument is not one double-quoted Go string literal
	faultEscape           // the argument is a string with an invalid escape or non-UTF-8 bytes
)

// mentionOf returns the byte offset of the first place in data that holds
// generatedPackage between two equal double quotes or backticks, at the
// opening quote, or -1.
func mentionOf(data []byte) int {
	name := []byte(generatedPackage)
	for from := 0; from < len(data); {
		i := bytes.Index(data[from:], name)
		if i < 0 {
			break
		}
		i += from
		end := i + len(name)
		if i > 0 && end < len(data) && (data[i-1] == '"' || data[i-1] == '`') && data[end] == data[i-1] {
			return i - 1
		}
		from = i + 1
	}
	return -1
}

type tokKind uint8

const (
	tokEOF tokKind = iota
	tokBad
	tokSemi
	tokIdent
	tokString
	tokRawString
	tokLParen
	tokRParen
	tokDot
	tokEq
	tokComma
	tokOther
)

type token struct {
	kind tokKind
	at   int
	raw  []byte
}

// reader lexes and parses the head of a Go file with Go's automatic semicolon
// insertion rules.
type reader struct {
	data       []byte
	at         int
	insertSemi bool
	hasPeek    bool
	peeked     token
	bad        *failure
}

// readHead reads the head of data by the Go grammar of wire/wagons.md. It
// returns the marker when the head matches up to the call's opening
// parenthesis; nil and no failure when it does not; and a failure when a
// string or block comment opened on the way is not closed.
func readHead(data []byte) (*call, *failure) {
	r := &reader{data: data}
	c := r.head()
	if r.bad != nil {
		return nil, r.bad
	}
	return c, nil
}

func (r *reader) head() *call {
	if bytes.HasPrefix(r.data, []byte("\xef\xbb\xbf")) {
		r.at = 3
	}
	// "package" PKG_IDENT semi
	tok := r.next()
	if tok.kind != tokIdent || string(tok.raw) != "package" {
		return nil
	}
	pkg := r.next()
	if pkg.kind != tokIdent || isGoKeyword(string(pkg.raw)) || string(pkg.raw) == "_" {
		return nil
	}
	if r.next().kind != tokSemi {
		return nil
	}

	// { importDecl semi }
	caravanCount := 0
	caravanAliasOK := false
	for {
		p := r.peek()
		if p.kind != tokIdent || string(p.raw) != "import" {
			break
		}
		r.next() // consume "import"
		ok, count, aliasOK := r.importDecl()
		if !ok {
			return nil
		}
		if count > 0 {
			caravanCount += count
			caravanAliasOK = aliasOK
		}
		if r.next().kind != tokSemi {
			return nil
		}
	}
	if caravanCount != 1 || !caravanAliasOK {
		return nil
	}

	// varDecl = "var" "_" "=" "_caravan" "." ("MarkWagon" | "MarkCaller") "(" ... ")" end
	varTok := r.next()
	if varTok.kind != tokIdent || string(varTok.raw) != "var" {
		return nil
	}
	blank := r.next()
	if blank.kind != tokIdent || string(blank.raw) != "_" {
		return nil
	}
	if r.next().kind != tokEq {
		return nil
	}
	alias := r.next()
	if alias.kind != tokIdent || string(alias.raw) != "_caravan" {
		return nil
	}
	if r.next().kind != tokDot {
		return nil
	}
	fn := r.next()
	if fn.kind != tokIdent {
		return nil
	}
	c := &call{at: varTok.at}
	switch string(fn.raw) {
	case "MarkWagon":
		c.role = source.Declares
	case "MarkCaller":
		c.role = source.Calls
	default:
		return nil
	}
	if r.next().kind != tokLParen {
		return nil
	}
	if !r.arguments(c) {
		return c
	}
	endTok := r.next()
	if r.bad != nil {
		return nil
	}
	if endTok.kind != tokSemi && endTok.kind != tokEOF {
		c.fault = faultShape
	}
	return c
}

// importDecl parses ( importSpec | "(" [ importSpec { semi importSpec } [ semi ] ] ")" ).
func (r *reader) importDecl() (ok bool, caravanCount int, aliasOK bool) {
	p := r.peek()
	if p.kind != tokLParen {
		specOK, isCaravan, isAliasOK := r.importSpec()
		if !specOK {
			return false, 0, false
		}
		if isCaravan {
			return true, 1, isAliasOK
		}
		return true, 0, false
	}
	r.next() // consume "("
	if r.peek().kind == tokRParen {
		r.next()
		return true, 0, false
	}
	for {
		specOK, isCaravan, isAliasOK := r.importSpec()
		if !specOK {
			return false, 0, false
		}
		if isCaravan {
			caravanCount++
			aliasOK = isAliasOK
		}
		sep := r.next()
		switch sep.kind {
		case tokRParen:
			return true, caravanCount, aliasOK
		case tokSemi:
			if r.peek().kind == tokRParen {
				r.next()
				return true, caravanCount, aliasOK
			}
		default:
			return false, 0, false
		}
	}
}

// importSpec parses [ "." | IDENT ] GO_STRING.
func (r *reader) importSpec() (ok bool, isCaravan bool, aliasOK bool) {
	var alias string
	switch p := r.peek(); p.kind {
	case tokDot:
		r.next()
		alias = "."
	case tokIdent:
		if isGoKeyword(string(p.raw)) {
			return false, false, false
		}
		r.next()
		alias = string(p.raw)
	}
	strTok := r.next()
	var s literal
	switch strTok.kind {
	case tokString:
		s = decodeInterpreted(strTok.raw)
	case tokRawString:
		s = decodeRaw(strTok.raw)
	default:
		return false, false, false
	}
	if !s.valid {
		return false, false, false
	}
	if s.value == generatedPackage {
		return true, true, alias == "_caravan"
	}
	return true, false, false
}

// arguments reads the call's five arguments, from just after "(" through ")".
func (r *reader) arguments(c *call) bool {
	failed := func(f fault, arg int) bool {
		c.fault, c.arg = f, arg
		return false
	}
	for i := 0; i < argumentCount; i++ {
		tok := r.next()
		if r.bad != nil {
			return false
		}
		switch tok.kind {
		case tokString:
			s := decodeInterpreted(tok.raw)
			if !s.valid {
				return failed(faultEscape, i)
			}
			c.values[i] = s.value
		case tokEOF, tokComma, tokRParen, tokSemi:
			return failed(faultShape, i)
		default:
			return failed(faultNotLiteral, i)
		}
		sep := r.next()
		if r.bad != nil {
			return false
		}
		last := i == argumentCount-1
		switch sep.kind {
		case tokComma:
		case tokRParen:
			if last {
				return true
			}
			return failed(faultShape, i)
		case tokEOF, tokSemi:
			return failed(faultShape, i)
		default:
			return failed(faultNotLiteral, i)
		}
	}
	// Trailing comma after the fifth argument, then ")".
	end := r.next()
	if r.bad != nil {
		return false
	}
	if end.kind != tokRParen {
		return failed(faultShape, argumentCount)
	}
	return true
}

func (r *reader) peek() token {
	if !r.hasPeek {
		r.peeked = r.scan()
		r.hasPeek = true
	}
	return r.peeked
}

func (r *reader) next() token {
	if r.hasPeek {
		r.hasPeek = false
		return r.peeked
	}
	return r.scan()
}

func (r *reader) scan() token {
	if r.bad != nil {
		return token{kind: tokBad, at: r.at}
	}
	// Skip horizontal whitespace and comments, applying Go ASI on newlines.
	for r.at < len(r.data) {
		c := r.data[r.at]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			r.at++
		case c == '\n':
			at := r.at
			r.at++
			if r.insertSemi {
				r.insertSemi = false
				return token{kind: tokSemi, at: at}
			}
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '/':
			at := r.at
			r.at += 2
			for r.at < len(r.data) && r.data[r.at] != '\n' {
				r.at++
			}
			if r.at < len(r.data) && r.data[r.at] == '\n' {
				r.at++
			}
			if r.insertSemi {
				r.insertSemi = false
				return token{kind: tokSemi, at: at}
			}
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '*':
			start := r.at
			n := bytes.Index(r.data[start+2:], []byte("*/"))
			if n < 0 {
				r.bad = &failure{at: start, reason: source.UnclosedComment}
				return token{kind: tokBad, at: start}
			}
			hasNL := bytes.IndexByte(r.data[start+2:start+2+n], '\n') >= 0
			r.at = start + 2 + n + 2
			if hasNL && r.insertSemi {
				r.insertSemi = false
				return token{kind: tokSemi, at: start}
			}
		default:
			return r.scanToken()
		}
	}
	return token{kind: tokEOF, at: r.at}
}

func (r *reader) scanToken() token {
	start := r.at
	c := r.data[start]
	switch c {
	case ';':
		r.at++
		r.insertSemi = false
		return token{kind: tokSemi, at: start}
	case '(':
		r.at++
		r.insertSemi = false
		return token{kind: tokLParen, at: start}
	case ')':
		r.at++
		r.insertSemi = true
		return token{kind: tokRParen, at: start}
	case '.':
		r.at++
		r.insertSemi = false
		return token{kind: tokDot, at: start}
	case '=':
		r.at++
		r.insertSemi = false
		return token{kind: tokEq, at: start}
	case ',':
		r.at++
		r.insertSemi = false
		return token{kind: tokComma, at: start}
	case '"':
		end, ok := scanInterpreted(r.data, start)
		if !ok {
			r.bad = &failure{at: start, reason: source.UnclosedString}
			return token{kind: tokBad, at: start}
		}
		r.at = end
		r.insertSemi = true
		return token{kind: tokString, at: start, raw: r.data[start+1 : end-1]}
	case '`':
		n := bytes.IndexByte(r.data[start+1:], '`')
		if n < 0 {
			r.bad = &failure{at: start, reason: source.UnclosedString}
			return token{kind: tokBad, at: start}
		}
		end := start + 1 + n + 1
		r.at = end
		r.insertSemi = true
		return token{kind: tokRawString, at: start, raw: r.data[start+1 : end-1]}
	}

	// Go identifier: Unicode letter or '_' followed by Unicode letters, digits, or '_'.
	ch, size := utf8.DecodeRune(r.data[start:])
	if ch == '_' || (ch != utf8.RuneError && unicode.IsLetter(ch)) {
		i := start + size
		for i < len(r.data) {
			b := r.data[i]
			if b < utf8.RuneSelf {
				if b == '_' || (b >= '0' && b <= '9') || (b|0x20 >= 'a' && b|0x20 <= 'z') {
					i++
					continue
				}
				break
			}
			rn, n := utf8.DecodeRune(r.data[i:])
			if rn == utf8.RuneError && n == 1 {
				break
			}
			if !unicode.IsLetter(rn) && !unicode.IsDigit(rn) {
				break
			}
			i += n
		}
		raw := r.data[start:i]
		r.at = i
		r.insertSemi = identInsertsSemi(string(raw))
		return token{kind: tokIdent, at: start, raw: raw}
	}

	r.at += max(size, 1)
	r.insertSemi = false
	return token{kind: tokOther, at: start, raw: r.data[start:r.at]}
}

func identInsertsSemi(s string) bool {
	if !isGoKeyword(s) {
		return true
	}
	switch s {
	case "break", "continue", "fallthrough", "return":
		return true
	}
	return false
}

func isGoKeyword(s string) bool {
	switch s {
	case "break", "default", "func", "interface", "select",
		"case", "defer", "go", "map", "struct",
		"chan", "else", "goto", "package", "switch",
		"const", "fallthrough", "if", "range", "type",
		"continue", "for", "import", "return", "var":
		return true
	}
	return false
}
