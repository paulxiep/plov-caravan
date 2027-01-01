// Package measure counts how many bytes parts of a definition come to when they are
// written out, without writing them. What reads a text counts so while it reads, and
// what is given a value built in Go counts so before anything makes a copy of it.
//
// The limits on these counts are here as well, so that both hold a definition to the same.
package measure

import (
	"strings"
	"unicode/utf8"
)

const (
	// MaxValues is how many values a definition may hold, those of a part that is used
	// several times counted for each use.
	MaxValues = 100_000
	// MaxPointers is what the JSON Pointers of all values may come to, in bytes.
	// Everything made from a tree writes such pointers out, for the positions of a
	// definition and for what the schema refuses, so a long key above many values
	// would take far more memory than the text. At the largest number of values
	// this leaves 335 bytes for each, and a pointer of ordinary names has some tens.
	MaxPointers = 32 << 20
	// MaxWritten is what the value a text holds may come to in bytes, written out as
	// encoding/json writes it, without spaces. In the tree the uses of an alias share one
	// text, but the typed definition and its digest are made by writing it out for each, so
	// a long string or key used many times would come to far more than the text. A text of
	// the largest size that uses nothing twice is ordinarily below this. An escape such as
	// \u003c for < takes six bytes, so one of 1.4 MB that is made of little else can
	// come to more.
	MaxWritten = 8 << 20
)

// Text returns how many bytes encoding/json writes between the quotes of a string. It
// writes some characters as escapes, those of HTML among them, and an escape for each
// byte that is not UTF-8.
func Text(s string) int {
	n := len(s)
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\' || c >= '\b' && c <= '\r' && c != '\v':
				n++
			case c < 0x20 || c == '<' || c == '>' || c == '&':
				n += len(`\u003c`) - 1
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			n += len(`\ufffd`) - 1
		case r == '\u2028' || r == '\u2029':
			n += len(`\u2028`) - size
		}
		i += size
	}
	return n
}

// Key returns how many bytes JSON has for a key and the colon after it, and for the
// comma before it when there is one.
func Key(key string, comma bool) int {
	n := len(`"":`) + Text(key)
	if comma {
		n++
	}
	return n
}

// Token returns how many bytes a key adds to a JSON Pointer. A byte that is not UTF-8
// counts as the character that stands for it once the key has been written as JSON.
func Token(key string) int {
	n := len("/") + len(key) + strings.Count(key, "~") + strings.Count(key, "/")
	if !utf8.ValidString(key) {
		for i := 0; i < len(key); {
			r, size := utf8.DecodeRuneInString(key[i:])
			if r == utf8.RuneError && size == 1 {
				n += len("\ufffd") - 1
			}
			i += size
		}
	}
	return n
}
