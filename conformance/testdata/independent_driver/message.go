package main

import (
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// checkMessage applies the rules of wire/wire-v2.md §3, "JSON text", to the
// bytes of a whole message before they are decoded: one valid UTF-8 JSON
// value, at most 256 arrays and objects open at once, each name once in its
// object, no half of a surrogate pair. encoding/json alone would keep the last
// of two equal names and replace half of a pair. Its float64 decoding, used
// here for every number, refuses those out of range.
func checkMessage(raw []byte) error {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return errors.New("not one UTF-8 JSON value")
	}
	// The syntax is known to be good, so only strings, brackets and numbers
	// need a look. names holds one set per open object, nil for an array.
	var names []map[string]bool
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '{' || c == '[':
			if len(names) == 256 {
				return errors.New("more than 256 levels of nesting")
			}
			var set map[string]bool
			if c == '{' {
				set = map[string]bool{}
			}
			names = append(names, set)
		case c == '}' || c == ']':
			names = names[:len(names)-1]
		case c == '-' || c >= '0' && c <= '9':
			end := i + 1
			for end < len(raw) && isNumberByte(raw[end]) {
				end++
			}
			var number float64
			if err := json.Unmarshal(raw[i:end], &number); err != nil {
				return errors.New("a number out of range")
			}
			i = end - 1
		case c == '"':
			end, whole := readString(raw, i)
			if !whole {
				return errors.New("half of a surrogate pair")
			}
			if next := skipSpace(raw, end); next < len(raw) && raw[next] == ':' {
				var name string
				if err := json.Unmarshal(raw[i:end], &name); err != nil {
					return err
				}
				set := names[len(names)-1]
				if set[name] {
					return errors.New("a name given twice in one object")
				}
				set[name] = true
			}
			i = end - 1
		}
	}
	return nil
}

func isNumberByte(c byte) bool {
	return c >= '0' && c <= '9' || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-'
}

func skipSpace(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\n' || raw[i] == '\r') {
		i++
	}
	return i
}

// readString returns the offset after the string that starts at raw[i], and
// whether each surrogate in it is one of a pair.
func readString(raw []byte, i int) (end int, whole bool) {
	whole = true
	afterHigh := false // the character just read is a high surrogate
	for i++; raw[i] != '"'; {
		high, low, size := false, false, 1
		if raw[i] == '\\' {
			size = 2
			if raw[i+1] == 'u' {
				size = 6
				// D800 to DBFF is a high surrogate, DC00 to DFFF a low one.
				if raw[i+2]|0x20 == 'd' {
					switch raw[i+3] | 0x20 {
					case '8', '9', 'a', 'b':
						high = true
					case 'c', 'd', 'e', 'f':
						low = true
					}
				}
			}
		}
		if low != afterHigh {
			whole = false
		}
		afterHigh = high
		i += size
	}
	return i + 1, whole && !afterHigh
}
