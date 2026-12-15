package python

import (
	"bytes"
	"unicode/utf8"
)

// litStatus is what reading a value as a literal found.
type litStatus uint8

const (
	litOK     litStatus = iota // one or more adjacent string literals
	litNone                    // None
	litNot                     // anything else: not a literal the rules read
	litEscape                  // a string literal with an escape that cannot be decoded
)

// literal reads the tokens of sp as None or as adjacent string literals with
// no prefix, or the prefix r or u, joined; parentheses around the whole are
// allowed. The first piece that is not such a literal decides.
func (a *analysis) literal(sp span) (string, litStatus) {
	from, to := sp.from, sp.to
	for from < to && a.isOp(from, "(") && a.toks[from].match == to-1 {
		from, to = from+1, to-1
	}
	if from >= to {
		return "", litNot
	}
	if to == from+1 && a.isName(from, "None") {
		return "", litNone
	}
	var out []byte
	for i := from; i < to; i++ {
		t := a.toks[i]
		if t.kind != str {
			return "", litNot
		}
		prefix := a.src[t.start : t.start+t.prefix]
		body := a.src[t.start+t.prefix+t.quote : t.end-t.quote]
		if hasLetter(prefix, 'b') || !utf8.Valid(body) {
			return "", litNot
		}
		body = lineEnds(body)
		if hasLetter(prefix, 'r') {
			out = append(out, body...)
			continue
		}
		var ok bool
		if out, ok = decode(out, body); !ok {
			return "", litEscape
		}
	}
	return string(out), litOK
}

// lineEnds returns b with each CRLF and lone CR written LF, as Python reads
// a source file.
func lineEnds(b []byte) []byte {
	if bytes.IndexByte(b, '\r') < 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\r' {
			out = append(out, '\n')
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
			}
			continue
		}
		out = append(out, b[i])
	}
	return out
}

// simpleEscapes are the one-character escapes of a string literal.
var simpleEscapes = map[byte]byte{
	'\\': '\\', '\'': '\'', '"': '"', 'a': 7, 'b': 8, 'f': 12, 'n': '\n', 'r': '\r', 't': '\t', 'v': 11,
}

// decode appends the value of the body of a string literal that is not raw
// to out. It reports false for an escape that cannot be decoded: \N{…},
// which needs Unicode's name table, a truncated \x, \u or \U, a surrogate
// and a code point past U+10FFFF. An unknown escape keeps its backslash, as
// Python does.
func decode(out, body []byte) ([]byte, bool) {
	for i := 0; i < len(body); {
		c := body[i]
		if c != '\\' || i+1 == len(body) {
			out = append(out, c)
			i++
			continue
		}
		e := body[i+1]
		if v, ok := simpleEscapes[e]; ok {
			out = append(out, v)
			i += 2
			continue
		}
		switch e {
		case '\n':
			i += 2
		case '0', '1', '2', '3', '4', '5', '6', '7':
			v, j := 0, i+1
			for j < len(body) && j < i+4 && body[j] >= '0' && body[j] <= '7' {
				v, j = v*8+int(body[j]-'0'), j+1
			}
			out, i = utf8.AppendRune(out, rune(v)), j
		case 'x', 'u', 'U':
			n := 2
			if e == 'u' {
				n = 4
			} else if e == 'U' {
				n = 8
			}
			v, ok := hexValue(body, i+2, n)
			if !ok || v > utf8.MaxRune || (v >= 0xD800 && v <= 0xDFFF) {
				return out, false
			}
			out, i = utf8.AppendRune(out, rune(v)), i+2+n
		case 'N':
			return out, false
		default:
			out = append(out, '\\')
			i++
		}
	}
	return out, true
}

// hexValue reads n hexadecimal digits of b at i.
func hexValue(b []byte, i, n int) (int, bool) {
	if i+n > len(b) {
		return 0, false
	}
	v := 0
	for _, c := range b[i : i+n] {
		switch {
		case isDigit(c):
			v = v*16 + int(c-'0')
		case c|0x20 >= 'a' && c|0x20 <= 'f':
			v = v*16 + int(c|0x20-'a') + 10
		default:
			return 0, false
		}
	}
	return v, true
}
