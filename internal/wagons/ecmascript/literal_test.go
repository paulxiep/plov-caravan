package ecmascript

import (
	"testing"
	"unicode/utf8"
)

func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		valid            bool
	}{
		{"plain text", "billing", "billing", true},
		{"nothing", "", "", true},
		{"a character outside ASCII", "café", "café", true},
		{"bytes that are not UTF-8", "a\xffb", "", false},
		{"a cut character", "caf\xc3", "", false},
		{"an encoded surrogate", "\xed\xa0\x80", "", false},
		{"the one-character escapes", `\\ \' \" \b \f \n \r \t \v`, "\\ ' \" \b \f \n \r \t \v", true},
		{"a hexadecimal escape is a code point, not a byte", `\xe9\x41`, "éA", true},
		{"a hexadecimal escape in capitals", `\xE9`, "é", true},
		{"a four-digit escape", `Aé€`, "Aé€", true},
		{"a braced escape", `\u{41}\u{00000041}\u{1F600}\u{10FFFF}`, "AA😀\U0010FFFF", true},
		{"a surrogate pair of two escapes", `😀`, "😀", true},
		{"a surrogate pair in lower case", `😀`, "😀", true},
		{"a pair with a braced half", `\u{D83D}\uDE00`, "😀", true},
		{"a pair with both halves braced", `\u{D83D}\u{DE00}`, "😀", true},
		{"a backslash is not a quotation mark", `a\\b`, `a\b`, true},
		{"a line feed escape is not a line", `a\nb`, "a\nb", true},
		{"an escape past the list: NUL", `\0`, "", false},
		{"an escape past the list: an octal", `\101`, "", false},
		{"an escape past the list: a letter", `\d`, "", false},
		{"an escape past the list: a slash", `\/`, "", false},
		{"an escape past the list: a line continuation", "\\\n", "", false},
		{"an escape past the list: N", `\N{x}`, "", false},
		{"a backslash at the end", `a\`, "", false},
		{"a hexadecimal escape cut short", `\x4`, "", false},
		{"a hexadecimal escape that is not hexadecimal", `\x4g`, "", false},
		{"a four-digit escape cut short", `\u004`, "", false},
		{"a four-digit escape that is not hexadecimal", `\u00zz`, "", false},
		{"a braced escape with no digits", `\u{}`, "", false},
		{"a braced escape that is not closed", `\u{41`, "", false},
		{"a braced escape with a digit that is not hexadecimal", `\u{4g}`, "", false},
		{"a braced escape past the last code point", `\u{110000}`, "", false},
		{"a braced escape far past the last code point", `\u{FFFFFFFFFFFF}`, "", false},
		{"a high surrogate alone", `\uD83D`, "", false},
		{"a high surrogate before text", `\uD83Dx`, "", false},
		{"a high surrogate before an escape that is not a low one", `\uD83DA`, "", false},
		{"a high surrogate before a high one", `\uD83D\uD83D`, "", false},
		{"a low surrogate alone", `\uDE00`, "", false},
		{"a braced surrogate alone", `\u{DE00}`, "", false},
		{"a good escape does not hide a later bad one", `A\d`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := decode([]byte(tc.body))
			if got.valid != tc.valid || got.value != tc.want {
				t.Errorf("got %+v, want %q valid=%v", got, tc.want, tc.valid)
			}
			if got.valid && !utf8.ValidString(got.value) && utf8.ValidString(tc.body) {
				t.Errorf("a valid text decoded to bytes that are not: %q", got.value)
			}
		})
	}
}

func TestQuoted(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		end       int // 0 for a string that is not closed
	}{
		{"double quotation marks", `"ab"x`, 4},
		{"single quotation marks", `'ab'x`, 4},
		{"the other quotation mark inside", `"a'b"`, 5},
		{"an escaped quotation mark", `"a\"b"`, 6},
		{"an escaped backslash before the closing mark", `"a\\"`, 5},
		{"a closing mark that is escaped is not one", `"a\"`, 0},
		{"a line feed", "\"a\nb\"", 0},
		{"a carriage return", "\"a\rb\"", 0},
		{"an escaped line feed", "\"a\\\nb\"", 0},
		{"an escaped carriage return", "\"a\\\rb\"", 0},
		{"a line separator is part of the string", "\"a b\"", 7},
		{"the end of the file", `"ab`, 0},
		{"a backslash at the end of the file", `"ab\`, 0},
		{"an empty string", `""`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if end, ok := quoted([]byte(tc.src), 0); end != tc.end || ok != (tc.end > 0) {
				t.Errorf("got %d, %v, want %d", end, ok, tc.end)
			}
		})
	}
}
