package ecmascript

import (
	"bytes"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// generatedPackage is the module a generated module imports its helpers from.
const generatedPackage = "caravan-rpc/generated"

// argumentCount is the number of arguments of the marker's call.
const argumentCount = 5

// failure is a head that cannot be read to its end: where, and why.
type failure struct {
	at     int
	reason string
}

// call is a generated module's marker, read as far as the grammar goes.
type call struct {
	role source.Role
	at   int // the offset of the marker's const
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
	faultNotLiteral       // the argument is not one plain string
	faultEscape           // the argument is a string with an escape outside the list
)

// mentionOf returns the offset of the first place in data that holds the
// package's name between two equal quotation marks, at the opening one, or -1.
func mentionOf(data []byte) int {
	name := []byte(generatedPackage)
	for from := 0; from < len(data); {
		i := bytes.Index(data[from:], name)
		if i < 0 {
			break
		}
		i += from
		end := i + len(name)
		if i > 0 && end < len(data) && (data[i-1] == '"' || data[i-1] == '\'') && data[end] == data[i-1] {
			return i - 1
		}
		from = i + 1
	}
	return -1
}

// reader reads the head: tokens one after another, with no look-behind. A
// method that does not find what it asks for leaves the reader where it is and
// returns false; one that cannot read on because a string or a comment is not
// closed also sets bad.
type reader struct {
	data    []byte
	at      int
	newline bool     // the last skip passed a line terminator
	mark    int      // the offset of the last keyword taken
	bad     *failure // set when the head cannot be read on
}

// readHead reads the head of data by the grammar of wire/wagons.md. It returns
// the marker when the head matches up to the call's opening parenthesis; nil
// and no failure when it does not; and a failure when a string or a comment
// opened on the way is not closed.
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
	if bytes.HasPrefix(r.data[r.at:], []byte("#!")) {
		r.toLineEnd()
	}
	if !r.directives() || !r.importStatement() {
		return nil
	}
	if !r.keyword("const") {
		return nil
	}
	c := &call{at: r.mark}
	if !r.keyword("$pin") || !r.punct('=') || !r.keyword("$") || !r.punct('.') {
		return nil
	}
	switch {
	case r.keyword("wagon"):
		c.role = source.Declares
	case r.keyword("caller"):
		c.role = source.Calls
	default:
		return nil
	}
	if !r.punct('(') {
		return nil
	}
	if !r.arguments(c) {
		return c
	}
	// The statement is read only when the arguments are right.
	if !r.last() && r.bad == nil {
		c.fault = faultShape
	}
	return c
}

// directives reads each statement that is only a string, then reports
// whether the next token is not one.
func (r *reader) directives() bool {
	for r.skip() {
		if r.at == len(r.data) || (r.data[r.at] != '"' && r.data[r.at] != '\'') {
			return true
		}
		if s, ok := r.str(); !ok || !s.valid || !r.end() {
			return false
		}
	}
	return false
}

// importStatement reads import * as $ from "caravan-rpc/generated".
func (r *reader) importStatement() bool {
	if !r.keyword("import") || !r.punct('*') || !r.keyword("as") || !r.keyword("$") || !r.keyword("from") {
		return false
	}
	if !r.skip() || r.at == len(r.data) || (r.data[r.at] != '"' && r.data[r.at] != '\'') {
		return false
	}
	s, ok := r.str()
	return ok && s.valid && s.value == generatedPackage && r.end()
}

// last reads what may follow the call's closing parenthesis: a semicolon, the
// end of the file, or a line terminator before a word that does not continue
// the expression.
func (r *reader) last() bool {
	if !r.skip() {
		return false
	}
	if r.at == len(r.data) || r.data[r.at] == ';' {
		return true
	}
	if !r.newline || r.data[r.at] >= '0' && r.data[r.at] <= '9' {
		return false
	}
	w := r.word()
	return w != "" && w != "in" && w != "instanceof"
}

// end reads the end of a statement: a semicolon, or a line terminator before
// the next token. It leaves the reader at the next token.
func (r *reader) end() bool {
	if !r.skip() {
		return false
	}
	if r.at < len(r.data) && r.data[r.at] == ';' {
		r.at++
		return true
	}
	return r.newline
}

// punct takes the next token when it is the byte c.
func (r *reader) punct(c byte) bool {
	if !r.skip() || r.at == len(r.data) || r.data[r.at] != c {
		return false
	}
	r.at++
	return true
}

// keyword takes the next token when it is the word w, a whole identifier.
func (r *reader) keyword(w string) bool {
	if !r.skip() || r.word() != w {
		return false
	}
	r.mark = r.at
	r.at += len(w)
	return true
}

// str reads the string at the reader, which stands at a quotation mark. A
// string that is not closed is a failure at its opening quotation mark.
func (r *reader) str() (literal, bool) {
	end, ok := quoted(r.data, r.at)
	if !ok {
		r.bad = &failure{r.at, source.UnclosedString}
		return literal{}, false
	}
	s := decode(r.data[r.at+1 : end-1])
	r.at = end
	return s, true
}

// word returns the identifier that starts at the reader: letters, digits, _, $
// and every character that is not a space or a line terminator. It is "" at
// anything else.
func (r *reader) word() string {
	i := r.at
	for i < len(r.data) {
		c := r.data[i]
		if c < utf8.RuneSelf {
			if !(c == '_' || c == '$' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z') {
				break
			}
			i++
			continue
		}
		ch, n := utf8.DecodeRune(r.data[i:])
		if space, newline := spaceRune(ch); space || newline {
			break
		}
		i += n
	}
	return string(r.data[r.at:i])
}

// skip moves past spaces, line terminators and comments, and notes whether a
// line terminator, or a block comment that holds one, was among them. It
// returns false, with bad set, for a block comment that is not closed.
func (r *reader) skip() bool {
	r.newline = false
	for r.at < len(r.data) {
		c := r.data[r.at]
		switch {
		case c == ' ' || c == '\t' || c == '\v' || c == '\f':
			r.at++
		case c == '\n' || c == '\r':
			r.newline = true
			r.at++
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '/':
			r.toLineEnd()
		case c == '/' && r.at+1 < len(r.data) && r.data[r.at+1] == '*':
			n := bytes.Index(r.data[r.at+2:], []byte("*/"))
			if n < 0 {
				r.bad = &failure{r.at, source.UnclosedComment}
				return false
			}
			if holdsLineTerminator(r.data[r.at+2 : r.at+2+n]) {
				r.newline = true
			}
			r.at += n + 4
		case c < utf8.RuneSelf:
			return true
		default:
			ch, n := utf8.DecodeRune(r.data[r.at:])
			space, newline := spaceRune(ch)
			if !space && !newline {
				return true
			}
			r.newline = r.newline || newline
			r.at += n
		}
	}
	return true
}

// toLineEnd moves to the next line terminator, or to the end of the file.
func (r *reader) toLineEnd() {
	for r.at < len(r.data) && !r.atLineTerminator() {
		r.at++
	}
}

func (r *reader) atLineTerminator() bool {
	ch, _ := utf8.DecodeRune(r.data[r.at:])
	_, newline := spaceRune(ch)
	return newline || r.data[r.at] == '\n' || r.data[r.at] == '\r'
}

func holdsLineTerminator(b []byte) bool {
	for i := 0; i < len(b); {
		ch, n := utf8.DecodeRune(b[i:])
		if _, newline := spaceRune(ch); newline || b[i] == '\n' || b[i] == '\r' {
			return true
		}
		i += n
	}
	return false
}

// spaceRune reports whether ch is a space of the language or a line
// terminator, outside ASCII.
func spaceRune(ch rune) (space, newline bool) {
	switch {
	case ch == 0x2028 || ch == 0x2029:
		return false, true
	case ch == 0xA0 || ch == 0xFEFF || ch == 0x1680 || ch >= 0x2000 && ch <= 0x200A ||
		ch == 0x202F || ch == 0x205F || ch == 0x3000:
		return true, false
	}
	return false, false
}
