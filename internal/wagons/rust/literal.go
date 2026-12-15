package rust

import (
	"strings"
	"unicode/utf8"
)

// reading is what a marker's argument value is.
type reading uint8

const (
	readOK     reading = iota // a string literal, decoded
	notLiteral                // anything else: a name, an expression, a byte or C string
	badEscape                 // a string literal with an escape that cannot be decoded
)

// stringValue reads the value tokens [from, to) as one string literal, plain
// or raw, and decodes it. A suffix, a byte or C string, more than one token,
// or text that is not UTF-8 once decoded is not a literal.
func (r *reader) stringValue(from, to int) (string, reading) {
	if to-from != 1 {
		return "", notLiteral
	}
	t := r.toks[from]
	if t.kind != literal || t.suffixed || (t.lit != litStr && t.lit != litRawStr) {
		return "", notLiteral
	}
	body := r.data[t.quote+1 : t.unquote]
	var s string
	if t.lit == litRawStr {
		s = strings.ReplaceAll(string(body), "\r\n", "\n")
	} else {
		var ok bool
		if s, ok = unescape(body); !ok {
			return "", badEscape
		}
	}
	if !utf8.ValidString(s) {
		return "", notLiteral
	}
	return s, readOK
}

// unescape decodes the body of a Rust string literal: \n \r \t \\ \0 \' \",
// \xHH up to \x7F, \u{H…} of one to six hex digits naming a Unicode scalar
// value, and a backslash before a line feed, which drops the line feed and
// the whitespace after it. A carriage return before a line feed is dropped,
// as the compiler reads the file.
func unescape(s []byte) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\r' && at(s, i+1) == '\n':
			i++
			continue
		case c != '\\':
			b.WriteByte(c)
			i++
			continue
		}
		e := at(s, i+1)
		if v, ok := simpleEscape(e); ok {
			b.WriteByte(v)
			i += 2
			continue
		}
		switch e {
		case '\n', '\r':
			if e == '\r' && at(s, i+2) != '\n' {
				return "", false
			}
			i += 2
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
				i++
			}
		case 'x':
			hi, lo := hexValue(at(s, i+2)), hexValue(at(s, i+3))
			if hi < 0 || lo < 0 || hi > 7 {
				return "", false
			}
			b.WriteByte(byte(hi<<4 | lo))
			i += 4
		case 'u':
			r, n, ok := unicodeEscape(s[i+2:])
			if !ok {
				return "", false
			}
			b.WriteRune(r)
			i += 2 + n
		default:
			return "", false
		}
	}
	return b.String(), true
}

// simpleEscape decodes the escape of one character after a backslash.
func simpleEscape(e byte) (byte, bool) {
	switch e {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '0':
		return 0, true
	case '\\', '\'', '"':
		return e, true
	}
	return 0, false
}

// unicodeEscape reads "{H…}" at the start of s: one to six hex digits,
// underscores allowed after the first, naming a Unicode scalar value. It
// returns the rune and the bytes read.
func unicodeEscape(s []byte) (rune, int, bool) {
	if at(s, 0) != '{' || hexValue(at(s, 1)) < 0 {
		return 0, 0, false
	}
	v, n := 0, 0
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '}':
			if v > utf8.MaxRune || 0xD800 <= v && v <= 0xDFFF {
				return 0, 0, false
			}
			return rune(v), i + 1, true
		case c == '_':
		case hexValue(c) >= 0:
			n++
			if n > 6 {
				return 0, 0, false
			}
			v = v<<4 | hexValue(c)
		default:
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// hexValue returns the value of a hex digit, or -1.
func hexValue(c byte) int {
	switch {
	case '0' <= c && c <= '9':
		return int(c - '0')
	case 'a' <= c && c <= 'f':
		return int(c-'a') + 10
	case 'A' <= c && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
