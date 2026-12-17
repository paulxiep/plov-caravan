package ecmascript

import "unicode/utf8"

// literal is a string token of the head, decoded.
type literal struct {
	value string
	// valid is false when the string holds an escape outside the list the
	// rules read, or bytes that are not UTF-8; value is then empty.
	valid bool
}

// quoted returns the offset after the string that opens at data[i], a single
// or a double quotation mark. A string lies on one line: a line feed or a
// carriage return, escaped or not, is not part of it.
func quoted(data []byte, i int) (int, bool) {
	q := data[i]
	for j := i + 1; j < len(data); {
		switch c := data[j]; {
		case c == q:
			return j + 1, true
		case c == '\n' || c == '\r':
			return 0, false
		case c == '\\':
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

// decode returns the value of the body of a string, which is not valid when its
// bytes are not UTF-8. It reads these escapes
// and no other: \\ \' \" \b \f \n \r \t \v, \xHH, \uHHHH and \u{H…}. A
// surrogate stands only as the first of two \u escapes that make a pair.
func decode(body []byte) literal {
	if !utf8.Valid(body) {
		return literal{}
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		if body[i] != '\\' {
			out = append(out, body[i])
			i++
			continue
		}
		if i+1 == len(body) {
			return literal{}
		}
		switch e := body[i+1]; e {
		case '\\', '\'', '"':
			out, i = append(out, e), i+2
		case 'b', 'f', 'n', 'r', 't', 'v':
			out, i = append(out, controls[e]), i+2
		case 'x':
			v, n, ok := hexRune(body, i+2, 2)
			if !ok {
				return literal{}
			}
			out, i = utf8.AppendRune(out, v), n
		case 'u':
			v, n, ok := unicodeEscape(body, i)
			if ok && v >= 0xD800 && v <= 0xDBFF {
				var low rune
				if low, n, ok = followingLow(body, n); ok {
					v = 0x10000 + (v-0xD800)<<10 + (low - 0xDC00)
				}
			}
			if !ok || (v >= 0xD800 && v <= 0xDFFF) {
				return literal{}
			}
			out, i = utf8.AppendRune(out, v), n
		default:
			return literal{}
		}
	}
	return literal{value: string(out), valid: true}
}

var controls = map[byte]byte{'b': 8, 'f': 12, 'n': '\n', 'r': '\r', 't': '\t', 'v': 11}

// unicodeEscape reads \uHHHH or \u{H…} at body[i:], and returns its value and
// the offset after it.
func unicodeEscape(body []byte, i int) (rune, int, bool) {
	if i+2 >= len(body) || body[i+2] != '{' {
		return hexRune(body, i+2, 4)
	}
	var v rune
	j := i + 3
	for ; j < len(body) && body[j] != '}'; j++ {
		d, ok := hexDigit(body[j])
		if !ok {
			return 0, 0, false
		}
		if v = v<<4 | d; v > utf8.MaxRune {
			return 0, 0, false
		}
	}
	if j == i+3 || j == len(body) {
		return 0, 0, false
	}
	return v, j + 1, true
}

// followingLow reads a \u escape at body[i:] that is a low surrogate.
func followingLow(body []byte, i int) (rune, int, bool) {
	if i+1 >= len(body) || body[i] != '\\' || body[i+1] != 'u' {
		return 0, 0, false
	}
	v, n, ok := unicodeEscape(body, i)
	return v, n, ok && v >= 0xDC00 && v <= 0xDFFF
}

// hexRune reads n hexadecimal digits of b at i, and returns their value and
// the offset after them.
func hexRune(b []byte, i, n int) (rune, int, bool) {
	if i+n > len(b) {
		return 0, 0, false
	}
	var v rune
	for _, c := range b[i : i+n] {
		d, ok := hexDigit(c)
		if !ok {
			return 0, 0, false
		}
		v = v<<4 | d
	}
	return v, i + n, true
}

func hexDigit(c byte) (rune, bool) {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0'), true
	case c|0x20 >= 'a' && c|0x20 <= 'f':
		return rune(c|0x20-'a') + 10, true
	}
	return 0, false
}
