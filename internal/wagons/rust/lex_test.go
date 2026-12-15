package rust

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// render writes tokens as kind:text, a bracket as itself.
func render(data []byte, toks []token) string {
	var parts []string
	for _, t := range toks {
		text := string(data[t.start:t.end])
		switch t.kind {
		case word:
			text = "w:" + text
		case lifetime:
			text = "t:" + text
		case punct:
			text = "p:" + text
		case literal:
			text = [...]string{"n:", "s:", "r:", "b:"}[t.lit] + text
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " ")
}

func TestTokens(t *testing.T) {
	rows := []struct{ name, src, want string }{
		{"nested block comments end at their own close", "a /* x /* y */ z */ b", "w:a w:b"},
		{"line, outer doc and inner doc comments", "a // x\n/// doc\n//! inner\nb", "w:a w:b"},
		{"block doc comments", "/** d */ a /*! e */ /**/ b", "w:a w:b"},
		{"escapes in a string", `"a\"b\\" c`, `s:"a\"b\\" w:c`},
		{"a line continuation in a string", "\"a\\\n   b\" c", "s:\"a\\\n   b\" w:c"},
		{"byte and C strings", `b"x" c"y" br"z" cr#"w"#`, `b:b"x" b:c"y" b:br"z" b:cr#"w"#`},
		{"a raw string holding quotes and fewer hashes", `r##"a "# b"## x`, `r:r##"a "# b"## w:x`},
		{"a raw string with no hashes", `r"a\" x`, `r:r"a\" w:x`},
		{"a suffix belongs to its string", `"x"suf y`, `s:"x"suf w:y`},
		{"raw identifiers", "r#trait r#type r", "w:r#trait w:r#type w:r"},
		{"chars and lifetimes", `'a' 'a '\'' '\u{1F600}' 'static`, `n:'a' t:'a n:'\'' n:'\u{1F600}' t:'static`},
		{"a char of several bytes and a raw lifetime", "'é' 'r#a", "n:'é' t:'r#a"},
		{"byte chars", `b'x' b'\''`, `n:b'x' n:b'\''`},
		{"a range of numbers is two dots", "1..2", "n:1 p:. p:. n:2"},
		{"hex, binary, floats and suffixes", "0x1F 0b1010_u8 1.5e-3 1u8 2E+5", "n:0x1F n:0b1010_u8 n:1.5e-3 n:1u8 n:2E+5"},
		{"a tuple index is not a float", "x.0 .1", "w:x p:. n:0 p:. n:1"},
		{"a shebang line is skipped", "#!/usr/bin/env run\nfn", "w:fn"},
		{"an inner attribute is not a shebang", "#![allow(x)]", "p:# p:! [ w:allow ( w:x ) ]"},
		{"an inner attribute after a comment is not a shebang", "#! /* c */ [a]", "p:# p:! [ w:a ]"},
		{"a byte-order mark is skipped", "\xef\xbb\xbfa", "w:a"},
		{"carriage returns are spaces", "a\r\nb\r\n", "w:a w:b"},
		{"bytes of 0x80 and more are identifier bytes", "caf\xc3\xa9 \xff", "w:café w:\xff"},
		{"punctuation is one byte each", "a::b!()", "w:a p:: p:: w:b p:! ( )"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			toks, f := lex([]byte(r.src))
			if f != nil {
				t.Fatalf("lex failed at %d: %s", f.at, f.reason)
			}
			if got := render([]byte(r.src), toks); got != r.want {
				t.Errorf("got  %s\nwant %s", got, r.want)
			}
		})
	}
}

func TestTokenFailures(t *testing.T) {
	rows := []struct {
		name, src string
		at        int
		reason    string
	}{
		{"an unclosed string stands at its quote", `x "abc`, 2, source.UnclosedString},
		{"an unclosed byte string stands at its quote", `b"abc`, 1, source.UnclosedString},
		{"a raw string missing its closing hash", `r#"abc"`, 2, source.UnclosedString},
		{"an escaped quote does not close", `"abc\"`, 0, source.UnclosedString},
		{"an unclosed nested comment stands at the outer one", "a /* /* */", 2, source.UnclosedComment},
		{"a quote that is neither char nor lifetime", "'1", 0, source.UnclosedString},
		{"a unicode escape with no closing brace in a char", `'\u{41`, 0, source.UnclosedString},
		{"an unclosed bracket stands at its opening", "fn f() {", 7, source.UnclosedBracket},
		{"of several unclosed brackets, the innermost", "{ ( [", 4, source.UnclosedBracket},
		{"a closing bracket with no opening", "a )", 2, source.UnopenedBracket},
		{"a closing bracket that matches nothing open", "( ]", 2, source.UnopenedBracket},
		{"a closing bracket that skips an open one", "{ ( }", 2, source.UnclosedBracket},
		{"257 brackets", strings.Repeat("(", 257) + strings.Repeat(")", 257), 256, source.TooDeep},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			_, f := lex([]byte(r.src))
			if f == nil {
				t.Fatal("lex succeeded")
			}
			if f.at != r.at || f.reason != r.reason {
				t.Errorf("got %d %q, want %d %q", f.at, f.reason, r.at, r.reason)
			}
		})
	}
}

func TestNestingLimit(t *testing.T) {
	src := strings.Repeat("[", source.MaxNesting) + strings.Repeat("]", source.MaxNesting)
	toks, f := lex([]byte(src))
	if f != nil || len(toks) != 2*source.MaxNesting || toks[0].pair != len(toks)-1 {
		t.Fatalf("256 brackets: failure %v, %d tokens", f, len(toks))
	}
}

func TestUnescape(t *testing.T) {
	rows := []struct {
		name, body, want string
		ok               bool
	}{
		{"simple escapes", `a\n\r\t\\\0\'\"b`, "a\n\r\t\\\x00'\"b", true},
		{"a hex escape", `\x41\x7f`, "A\x7f", true},
		{"a hex escape past 0x7f", `\x80`, "", false},
		{"a hex escape with one digit", `\x4`, "", false},
		{"a hex escape that is not hex", `\xZZ`, "", false},
		{"a hex escape at the end", `\x`, "", false},
		{"a unicode escape", `\u{41}\u{1F600}`, "A\U0001F600", true},
		{"underscores in a unicode escape", `\u{1_F6_00}`, "\U0001F600", true},
		{"a unicode escape starting with an underscore", `\u{_41}`, "", false},
		{"a unicode escape with no closing brace", `\u{41`, "", false},
		{"a unicode escape with no digits", `\u{}`, "", false},
		{"a unicode escape of seven digits", `\u{0000041}`, "", false},
		{"a unicode escape past the last scalar", `\u{110000}`, "", false},
		{"a unicode escape of a surrogate", `\u{D800}`, "", false},
		{"a unicode escape without braces", `\u41`, "", false},
		{"an unknown escape", `a\qb`, "", false},
		{"a backslash at the end", `a\`, "", false},
		{"a line continuation drops the whitespace after it", "a\\\n  \t\n b", "ab", true},
		{"a line continuation after a carriage return", "a\\\r\n  b", "ab", true},
		{"a carriage return before a line feed is dropped", "a\r\nb", "a\nb", true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, ok := unescape([]byte(r.body))
			if got != r.want || ok != r.ok {
				t.Errorf("got %q %v, want %q %v", got, ok, r.want, r.ok)
			}
		})
	}
}
