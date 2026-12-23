package java

import (
	"bytes"
	"unicode/utf8"
)

// literal is a Java string literal's body, decoded.
type literal struct {
	value string
	valid bool
}

// scanString returns the offset after the string literal that opens at
// data[i] (which is '"'). A line terminator before the closing quotation
// mark, escaped or not, leaves it unclosed.
func scanString(data []byte, i int) (int, bool) {
	for j := i + 1; j < len(data); {
		switch data[j] {
		case '"':
			return j + 1, true
		case '\n', '\r':
			return 0, false
		case '\\':
			if j+1 == len(data) || data[j+1] == '\n' || data[j+1] == '\r' {
				return 0, false
			}
			j += 2
		default:
			j++
		}
	}
	return 0, false
}

// decode decodes the body of a Java string literal as Java reads it: the
// source bytes are UTF-8, and an escape is one of \b \s \t \n \f \r \" \' \\ or
// an octal escape, which names the character of that value (U+0000 to U+00FF),
// not a byte. An octal escape ends where Java ends it: after three digits when
// the first is 0 to 3, after two otherwise. The bytes \u anywhere in the body,
// a text that is not UTF-8 and any other escape make the literal unreadable.
// The decoded text is returned as its UTF-8 bytes.
func decode(body []byte) literal {
	if bytes.Contains(body, []byte(`\u`)) {
		return literal{}
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		if body[i] != '\\' {
			r, n := utf8.DecodeRune(body[i:])
			if r == utf8.RuneError && n <= 1 {
				return literal{}
			}
			out = append(out, body[i:i+n]...)
			i += n
			continue
		}
		if i+1 == len(body) {
			return literal{}
		}
		switch e := body[i+1]; e {
		case 'b':
			out, i = append(out, '\b'), i+2
		case 's':
			out, i = append(out, ' '), i+2
		case 't':
			out, i = append(out, '\t'), i+2
		case 'n':
			out, i = append(out, '\n'), i+2
		case 'f':
			out, i = append(out, '\f'), i+2
		case 'r':
			out, i = append(out, '\r'), i+2
		case '"', '\'', '\\':
			out, i = append(out, e), i+2
		case '0', '1', '2', '3', '4', '5', '6', '7':
			limit := 2
			if e <= '3' {
				limit = 3
			}
			v, n := int(e-'0'), 1
			for n < limit && i+1+n < len(body) && body[i+1+n] >= '0' && body[i+1+n] <= '7' {
				v = v*8 + int(body[i+1+n]-'0')
				n++
			}
			out, i = utf8.AppendRune(out, rune(v)), i+1+n
		default:
			return literal{}
		}
	}
	return literal{value: string(out), valid: true}
}
