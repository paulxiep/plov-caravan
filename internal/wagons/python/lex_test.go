package python

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// tokens renders the logical lines of src as "indent|token token …",
// separated by " / ". The literal text of an f- or t-string is not a token.
func tokens(src string) (string, *failure) {
	lx, bad := lex([]byte(src), true)
	if bad != nil {
		return "", bad
	}
	parts := make([]string, 0, len(lx.lines))
	for _, ln := range lx.lines {
		ts := make([]string, 0, ln.end-ln.first)
		for i := ln.first; i < ln.end; i++ {
			ts = append(ts, src[lx.toks[i].start:lx.toks[i].end])
		}
		parts = append(parts, fmt.Sprintf("%d|%s", ln.indent, strings.Join(ts, " ")))
	}
	return strings.Join(parts, " / "), nil
}

func TestTokens(t *testing.T) {
	rows := []struct {
		name, src, want string
	}{
		{"a simple statement", "x = 1\n", "0|x = 1"},
		{"every string prefix, in any case", `a = rb'x' Rb"y" u'z' B"w" R'v'` + "\n", `0|a = rb'x' Rb"y" u'z' B"w" R'v'`},
		{"f- and t-string prefixes open a string whose fields are tokens",
			`a = F'q' t"w" fr'{a}' tr"{b}" Rf'{c}'` + "\n", `0|a = F' ' t" " fr' { a } ' tr" { b } " Rf' { c } '`},
		{"a prefix-like name before a quote that is not a prefix", `ab"x"` + "\n", `0|ab "x"`},
		{"triple quotes span lines and hold single quotes", "s = '''a\n'b'\n''' + \"\"\"x\"\"\"\n", "0|s = '''a\n'b'\n''' + \"\"\"x\"\"\""},
		{"an escaped quote does not close a string, raw or not", `r'\'' + '\\' + "\""` + "\n", `0|r'\'' + '\\' + "\""`},
		{"a backslash and a line end continue a single-quoted string", "s = 'a\\\nb'\n", "0|s = 'a\\\nb'"},
		{"a replacement field with a nested field in its format spec", `f"{x:>{w}.{p}}"` + "\n", `0|f" { x { w } { p } } "`},
		{"doubled braces are text, a conversion is read", `f"{{a}} {b!r:{c}}"` + "\n", `0|f" { b ! r { c } } "`},
		{"the same quote inside a field, as Python 3.12 reads it", `f"{d["k"]}"` + "\n", `0|f" { d [ "k" ] } "`},
		{"another quote inside a field, as older Pythons read it", `f"{d['k']!s}"` + "\n", `0|f" { d [ 'k' ] ! s } "`},
		{"an f-string inside a field", `f'{f"{x}"}'` + "\n", `0|f' { f" { x } " } '`},
		{"a colon in a field starts its format spec, not a walrus", `f"{x:=10}" + (y := 1)` + "\n", `0|f" { x } " + ( y := 1 )`},
		{"a named escape in an f-string is not a field", `f"\N{BULLET} {x}"` + "\n", `0|f" { x } "`},
		{"a named escape in a raw f-string is a field", `rf"\N{x}"` + "\n", `0|rf" { x } "`},
		{"a triple-quoted f-string spans lines", "f'''{a}\n{b}'''\n", "0|f''' { a } { b } '''"},
		{"a comment ends at the line end", "x = 1  # note \"open\ny\n", "0|x = 1 / 0|y"},
		{"a backslash joins lines", "x = 1 + \\\n    2\n", "0|x = 1 + 2"},
		{"brackets join lines", "x = (1,\n  2)\n", "0|x = ( 1 , 2 )"},
		{"LF, CRLF and a lone CR end lines", "a\r\nb\rc\n", "0|a / 0|b / 0|c"},
		{"a form feed resets the indentation", "if x:\n\f    y\n", "0|if x : / 4|y"},
		{"tabs reach the next multiple of 8", "if x:\n\ty\n  \tz\n", "0|if x : / 8|y / 8|z"},
		{"a byte-order mark is skipped", "\xEF\xBB\xBFx\n", "0|x"},
		{"blank and comment lines are no logical lines", "\n  # c\n\nx\n", "0|x"},
		{"numbers stop where a name starts", "1if x else 0x1f+1e-5j\n", "0|1 if x else 0x1f + 1e-5j"},
		{"operators longest first", "a **= b // c -> d ... e := f != g\n", "0|a **= b // c -> d ... e := f != g"},
		{"bytes of 0x80 or more are identifier bytes", "caf\xc3\xa9 = \xff\n", "0|caf\xc3\xa9 = \xff"},
		{"a stray character is a token", "a \\ b $ c\n", `0|a \ b $ c`},
		{"no line end at the end of the file", "x = 1", "0|x = 1"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, bad := tokens(r.src)
			if bad != nil {
				t.Fatalf("lex failed at %d: %s", bad.at, bad.reason)
			}
			if got != r.want {
				t.Errorf("got  %q\nwant %q", got, r.want)
			}
			if _, bad := lex([]byte(r.src), false); bad != nil {
				t.Errorf("the check alone failed at %d: %s", bad.at, bad.reason)
			}
		})
	}
}

func TestTokensMalformed(t *testing.T) {
	rows := []struct {
		name, src string
		line, col int
		reason    string
	}{
		{"an unclosed single-quoted string, at its quote after the prefix", "x = rb'abc\ny = 1\n", 1, 7, source.UnclosedString},
		{"an unclosed single-quoted f-string at the line end", "y = f\"{a}\n", 1, 6, source.UnclosedString},
		{"an unclosed triple-quoted string at the end of the file", "s = \"\"\"abc\n", 1, 5, source.UnclosedString},
		{"an unclosed field of a triple-quoted f-string", "f\"\"\"{a\n", 1, 2, source.UnclosedString},
		{"an unclosed bracket, the innermost", "x = (1,\n[2\n", 2, 1, source.UnclosedBracket},
		{"a closing bracket with no opening", "x = 1)\n", 1, 6, source.UnopenedBracket},
		{"a closing bracket that does not match", "x = (1]\n", 1, 7, source.UnopenedBracket},
		{"a closing bracket inside a field that does not match", "f\"{a)}\"\n", 1, 5, source.UnopenedBracket},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			for _, keep := range []bool{true, false} {
				_, bad := lex([]byte(r.src), keep)
				if bad == nil {
					t.Fatalf("keep=%v: no failure", keep)
				}
				got := source.NewLines([]byte(r.src)).At(bad.at)
				if got.Line != r.line || got.Column != r.col || bad.reason != r.reason {
					t.Errorf("keep=%v: got %d:%d %s, want %d:%d %s", keep, got.Line, got.Column, bad.reason, r.line, r.col, r.reason)
				}
			}
		})
	}
}

func TestNesting(t *testing.T) {
	deep := func(n int) string { return strings.Repeat("(", n) + "x" + strings.Repeat(")", n) }
	head := "from caravan_rpc import wagon\n"
	fieldAt := source.MaxNesting + 3 // the column of the field's brace after 256 brackets and f"
	runRows(t, []row{
		{name: "256 brackets are read", src: "x = " + deep(source.MaxNesting) + "\n"},
		{name: "256 brackets are read in a file with the marker word", src: head + "x = " + deep(source.MaxNesting) + "\n"},
		{name: "the 257th bracket is too deep", src: "x = " + deep(source.MaxNesting+1) + "\n",
			finds: []f{{1, 5 + source.MaxNesting, malformedAt(source.TooDeep)}}},
		{name: "the 257th bracket is too deep in a file with the marker word", src: head + "x = " + deep(source.MaxNesting+1) + "\n",
			finds: []f{{2, 5 + source.MaxNesting, malformedAt(source.TooDeep)}}},
		{name: "a replacement field counts as a bracket",
			src:   strings.Repeat("(", source.MaxNesting) + `f"{x}"` + strings.Repeat(")", source.MaxNesting) + "\n",
			finds: []f{{1, fieldAt, malformedAt(source.TooDeep)}}},
		{name: "255 brackets and a field are read",
			src: strings.Repeat("(", source.MaxNesting-1) + `f"{x}"` + strings.Repeat(")", source.MaxNesting-1) + "\n"},
	})
}

func TestStatements(t *testing.T) {
	kinds := map[stmtKind]string{simple: "simple", decorator: "decorator", ifHead: "if", elifHead: "elif",
		elseHead: "else", whileHead: "while", forHead: "for", tryHead: "try", exceptHead: "except",
		finallyHead: "finally", withHead: "with", defHead: "def", classHead: "class", matchHead: "match", caseHead: "case"}
	scopes := map[scopeKind]string{moduleScope: "module", functionScope: "function", classScope: "class"}
	rows := []struct{ name, src, want string }{
		{"one-line suites and semicolons", "if a: b; c\nelse: d\n",
			"if<-@module simple<if@module simple<if@module else<-@module simple<else@module"},
		{"the scopes of def and class bodies", "class C:\n    x = 1\n    def f(self):\n        y = 2\n",
			"class<-@module simple<class@class def<class@class simple<def@function"},
		{"a decorator line before its class", "@w\nclass C: pass\n", "decorator<-@module class<-@module simple<class@class"},
		{"match and case by shape, as names elsewhere", "match x:\n    case 1:\n        pass\nmatch = 1\ncase = 2\nmatch(x)\nmatch.y: int\n",
			"match<-@module case<match@module simple<case@module simple<-@module simple<-@module simple<-@module simple<-@module"},
		{"a match subject in brackets", "match [a]:\n    case _: pass\n", "match<-@module case<match@module simple<case@module"},
		{"type as a statement and as a name", "type X = int\ntype = 2\nprint(type)\n", "simple<-@module simple<-@module simple<-@module"},
		{"a dedent to no earlier level closes the deeper blocks", "if a:\n        b\n    c\nd\n",
			"if<-@module simple<if@module simple<-@module simple<-@module"},
		{"an unexpected indent stays in its block", "x\n    y\nz\n", "simple<-@module simple<-@module simple<-@module"},
		{"async compound statements", "async def f():\n    async with a as b:\n        async for c in d:\n            pass\n",
			"def<-@module with<def@function for<with@function simple<for@function"},
		{"the colon of a lambda does not end a header", "if (lambda: 1)() and (lambda x: x): pass\n", "if<-@module simple<if@module"},
		{"a header with no block", "if a:\nb\n", "if<-@module simple<-@module"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			lx, bad := lex([]byte(r.src), true)
			if bad != nil {
				t.Fatalf("lex failed: %s", bad.reason)
			}
			p := statements([]byte(r.src), lx)
			parts := make([]string, 0, len(p.stmts))
			for _, s := range p.stmts {
				owner := "-"
				if s.owner >= 0 {
					owner = kinds[p.stmts[s.owner].kind]
				}
				parts = append(parts, fmt.Sprintf("%s<%s@%s", kinds[s.kind], owner, scopes[p.scopes[s.scope].kind]))
			}
			if got := strings.Join(parts, " "); got != r.want {
				t.Errorf("got  %s\nwant %s", got, r.want)
			}
		})
	}
}
