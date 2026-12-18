package golang

import "unicode/utf8"

// literal is a Go string token, decoded.
type literal struct {
	value string
	valid bool
}

// scanInterpreted returns the offset after the Go double-quoted string literal
// that opens at data[i] (which is '"'). A newline inside the string leaves it
// unclosed.
func scanInterpreted(data []byte, i int) (int, bool) {
	for j := i + 1; j < len(data); {
		switch data[j] {
		case '"':
			return j + 1, true
		case '\n':
			return 0, false
		case '\\':
			if j+1 == len(data) || data[j+1] == '\n' {
				return 0, false
			}
			j += 2
		default:
			j++
		}
	}
	return 0, false
}

// decodeRaw decodes the body of a Go raw backtick string literal by stripping
// carriage return bytes and checking that the result is valid UTF-8.
func decodeRaw(body []byte) literal {
	out := make([]byte, 0, len(body))
	for _, b := range body {
		if b != '\r' {
			out = append(out, b)
		}
	}
	if !utf8.Valid(out) {
		return literal{}
	}
	return literal{value: string(out), valid: true}
}

// decodeInterpreted decodes the body of a Go double-quoted string literal.
// Supported escapes: \a \b \f \n \r \t \v \\ \" \xHH \OOO (<= 255) \uHHHH and
// \UHHHHHHHH (valid Unicode scalar values, no surrogates). The decoded byte
// sequence must be valid UTF-8.
func decodeInterpreted(body []byte) literal {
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
		case 'a':
			out, i = append(out, '\a'), i+2
		case 'b':
			out, i = append(out, '\b'), i+2
		case 'f':
			out, i = append(out, '\f'), i+2
		case 'n':
			out, i = append(out, '\n'), i+2
		case 'r':
			out, i = append(out, '\r'), i+2
		case 't':
			out, i = append(out, '\t'), i+2
		case 'v':
			out, i = append(out, '\v'), i+2
		case '\\', '"':
			out, i = append(out, e), i+2
		case 'x':
			v, n, ok := hexValue(body, i+2, 2)
			if !ok {
				return literal{}
			}
			out, i = append(out, byte(v)), n
		case 'u':
			v, n, ok := hexValue(body, i+2, 4)
			if !ok || !validScalar(v) {
				return literal{}
			}
			out, i = utf8.AppendRune(out, v), n
		case 'U':
			v, n, ok := hexValue(body, i+2, 8)
			if !ok || !validScalar(v) {
				return literal{}
			}
			out, i = utf8.AppendRune(out, v), n
		case '0', '1', '2', '3', '4', '5', '6', '7':
			if i+4 > len(body) {
				return literal{}
			}
			var v int
			for _, d := range body[i+1 : i+4] {
				if d < '0' || d > '7' {
					return literal{}
				}
				v = v*8 + int(d-'0')
			}
			if v > 255 {
				return literal{}
			}
			out, i = append(out, byte(v)), i+4
		default:
			return literal{}
		}
	}
	if !utf8.Valid(out) {
		return literal{}
	}
	return literal{value: string(out), valid: true}
}

func validScalar(r rune) bool {
	return r >= 0 && r <= utf8.MaxRune && !(r >= 0xD800 && r <= 0xDFFF)
}

func hexValue(b []byte, i, n int) (rune, int, bool) {
	if i+n > len(b) {
		return 0, 0, false
	}
	var v rune
	for _, c := range b[i : i+n] {
		var d rune
		switch {
		case c >= '0' && c <= '9':
			d = rune(c - '0')
		case c >= 'a' && c <= 'f':
			d = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = rune(c-'A') + 10
		default:
			return 0, 0, false
		}
		v = v<<4 | d
	}
	return v, i + n, true
}
