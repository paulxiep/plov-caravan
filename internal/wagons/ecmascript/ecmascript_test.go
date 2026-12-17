package ecmascript

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

const (
	importStatement = "import * as $ from \"caravan-rpc/generated\";\n"
	fiveArguments   = `"ts", "billing.interface.json", "Billing", "1.4.0", "sha256:abc"`
	mention         = `"caravan-rpc/generated"`
	marker          = "const $pin"
)

// module is a generated module's head with the call's arguments given.
func module(role, arguments string) string {
	return importStatement + "const $pin = $." + role + "(" + arguments + ");\n"
}

var provider = module("wagon", fiveArguments)

// row is one source text and the whole File it must give. Where the marker or
// a finding stands is the first place in the text of its `at`; the position is
// worked out from the text, not stated.
type row struct {
	name string
	src  string
	at   string
	// A declaration, with the standard arguments' facts unless facts is set
	// (description, name, version, digest), or a finding built at the place.
	role  source.Role
	facts [4]string
	find  func(source.Position) diag.Diagnostic
	none  bool // the file gives nothing
}

func declares(name, src, at string) row { return row{name: name, src: src, at: at} }

func calls(name, src, at string) row { return row{name: name, src: src, at: at, role: source.Calls} }

func fails(name, src, at string, find func(source.Position) diag.Diagnostic) row {
	return row{name: name, src: src, at: at, find: find}
}

func nothing(name, src string) row { return row{name: name, src: src, none: true} }

// position finds the first place in src that starts with needle.
func position(t *testing.T, src, needle string) source.Position {
	t.Helper()
	i := strings.Index(src, needle)
	if i < 0 {
		t.Fatalf("the text has no %q", needle)
	}
	line := 1 + strings.Count(src[:i], "\n")
	return source.Position{Offset: i, Line: line, Column: i - strings.LastIndex(src[:i], "\n")}
}

func (r row) file(t *testing.T) source.File {
	t.Helper()
	if r.none {
		return source.File{}
	}
	at := position(t, r.src, r.at)
	if r.find != nil {
		return source.File{Findings: []diag.Diagnostic{r.find(at)}}
	}
	facts := [4]string{"billing.interface.json", "Billing", "1.4.0", "sha256:abc"}
	for i, f := range r.facts {
		if f != "" {
			facts[i] = f
		}
	}
	return source.File{Declarations: []source.Declaration{{
		Role: r.role, Name: facts[1], Description: &facts[0],
		Generated: &source.Generated{Version: facts[2], Digest: facts[3]},
		Markers:   []source.Position{at},
	}}}
}

func check(t *testing.T, lang source.Language, rows []row) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, want := lang.Recognize([]byte(r.src)), r.file(t)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got\n%s\nwant\n%s", show(got), show(want))
			}
		})
	}
}

func show(f source.File) string {
	var b strings.Builder
	for _, d := range f.Declarations {
		fmt.Fprintf(&b, "  %s %q %q %+v %+v\n", d.Role, d.Name, *d.Description, *d.Generated, d.Markers)
	}
	for _, x := range f.Findings {
		fmt.Fprintf(&b, "  %s %d:%d %s | %s\n", x.Code, x.Line, x.Column, x.Message, x.Hint)
	}
	return b.String()
}

func TestLanguages(t *testing.T) {
	ts, js := TypeScript(), JavaScript()
	if ts.Name != "typescript" || len(ts.Extensions) != 1 || ts.Extensions[0] != ".ts" || len(ts.Except) != 1 || ts.Except[0] != ".d.ts" {
		t.Errorf("TypeScript: %+v", ts)
	}
	if js.Name != "javascript" || len(js.Extensions) != 2 || js.Extensions[0] != ".js" || js.Extensions[1] != ".mjs" || len(js.Except) != 0 {
		t.Errorf("JavaScript: %+v", js)
	}
	if ts.ValidName("Billing") || js.ValidName("Billing") {
		t.Error("a name is listed without a description")
	}
}

func TestGrammar(t *testing.T) {
	withComments := "/* 1 */import/* 2 */*/* 3 */as/* 4 */$/* 5 */from/* 6 */\"caravan-rpc/generated\"/* 7 */;/* 8 */const/* 9 */$pin/* a *///\n" +
		"=/* b */$/* c */./* d */wagon/* e */(/* f */\"ts\"/* g */,/* h */\"billing.interface.json\",\"Billing\",\"1.4.0\",\"sha256:abc\"/* i */)/* j */;"
	check(t, TypeScript(), []row{
		declares("the generator's own form", provider, marker),
		calls("a caller", module("caller", fiveArguments), marker),
		declares("single quotation marks", "import * as $ from 'caravan-rpc/generated';\nconst $pin = $.wagon('ts', 'billing.interface.json', 'Billing', '1.4.0', 'sha256:abc');\n", marker),
		declares("no semicolons", "import * as $ from \"caravan-rpc/generated\"\nconst $pin = $.wagon("+fiveArguments+")\n", marker),
		declares("no semicolons, no final line feed", "import * as $ from \"caravan-rpc/generated\"\nconst $pin = $.wagon("+fiveArguments+")", marker),
		declares("a trailing comma", module("wagon", fiveArguments+","), marker),
		declares("the const on the import's line", "import * as $ from \"caravan-rpc/generated\"; const $pin = $.wagon("+fiveArguments+");\n", marker),
		declares("the arguments over lines", importStatement+"const $pin = $.wagon(\n  \"ts\",\n  \"billing.interface.json\",\n  \"Billing\",\n  \"1.4.0\",\n  \"sha256:abc\",\n);\n", marker),
		declares("a licence header that names the package", "/*\n * Licence.\n * \"caravan-rpc/generated\" is named here too.\n */\n"+provider, marker),
		declares("a line comment header", "// Licence\n// \"caravan-rpc/generated\"\n"+provider, marker),
		declares("a directive", "\"use strict\";\n"+provider, marker),
		declares("directives in both quotations, with and without semicolons", "'use strict'\n\"use client\";\n'x' // c\n"+provider, marker),
		declares("a directive among comments", "/* a */ \"use strict\" /* b */ ; /* c */\n"+provider, marker),
		declares("a shebang line", "#!/usr/bin/env node\n"+provider, marker),
		declares("a byte-order mark", "\xef\xbb\xbf"+provider, marker),
		declares("a byte-order mark, a shebang, a header and a directive", "\xef\xbb\xbf#!/usr/bin/env node\n/* h */\n\"use strict\";\n"+provider, marker),
		declares("a comment between every two tokens", withComments, "const/* 9 */"),
		declares("tabs, form feeds and vertical tabs for spaces", "import\t*\fas\v$ from\t\"caravan-rpc/generated\";\nconst\t$pin\t=\t$.wagon(\t"+fiveArguments+"\t);\n", "const\t"),
		declares("a no-break space, a byte-order mark and an ideographic space as spaces", "import\u00a0*\ufeffas $ from\u3000\"caravan-rpc/generated\";\nconst $pin = $.wagon("+fiveArguments+");\n", marker),
		declares("a line separator ends the import", "import * as $ from \"caravan-rpc/generated\"\u2028const $pin = $.wagon("+fiveArguments+")", marker),
		declares("a paragraph separator ends a directive", "\"use strict\"\u2029"+provider, marker),
		declares("a block comment with a line feed ends the import", "import * as $ from \"caravan-rpc/generated\" /*\n*/ const $pin = $.wagon("+fiveArguments+")", marker),
		declares("a carriage return alone ends the import", "import * as $ from \"caravan-rpc/generated\"\rconst $pin = $.wagon("+fiveArguments+")", marker),
		declares("carriage returns and line feeds", "import * as $ from \"caravan-rpc/generated\";\r\nconst $pin = $.wagon("+fiveArguments+");\r\n", marker),
		declares("code follows the module", provider+"export const x = 1;\n\"unclosed\n/* never closed", marker),
		declares("a newline between the tokens of the call", importStatement+"const $pin = $ .\nwagon\n(\n"+fiveArguments+");\n", marker),
		declares("a column counts bytes", "/* é */ "+importStatement+"/* é */ const $pin = $.wagon("+fiveArguments+");\n", marker),
		{name: "escapes decode", src: module("wagon", `"ts", "billing.interface.json", "Bill\u0069ng", "1\x2e4.0", "sha256:\u{61}b\u0063"`), at: marker},
		{name: "a name outside ASCII", src: module("wagon", `"ts", "x.interface.json", "Caf\u00e9", "1.4.0", "sha256:abc"`), at: marker,
			facts: [4]string{"x.interface.json", "Café", "", ""}},
		{name: "a surrogate pair", src: module("wagon", `"ts", "x.interface.json", "A\uD83D\uDE00", "1.4.0", "sha256:abc"`), at: marker,
			facts: [4]string{"x.interface.json", "A😀", "", ""}},
		{name: "quotation marks escaped", src: module("wagon", `"ts", "a\"b\'c.interface.json", "Billing", "1.4.0", "sha256:abc"`), at: marker,
			facts: [4]string{"a\"b'c.interface.json", "", "", ""}},
		{name: "a caller states the same facts", src: module("caller", `"ts", "x.interface.json", "X", "2.0.0", "sha256:def"`), at: marker, role: source.Calls,
			facts: [4]string{"x.interface.json", "X", "2.0.0", "sha256:def"}},
	})
}

func TestNothing(t *testing.T) {
	// A file that does not hold the package's name between equal quotation
	// marks gives nothing, whatever else it holds.
	for _, r := range []row{
		nothing("an empty file", ""),
		nothing("a module of another kind", "export const x = 1;\n"),
		nothing("a file that is not closed", "/* never closed\n\"nor this"),
		nothing("the name in no quotation marks", "import * as $ from caravan-rpc/generated;\n"+provider[len(importStatement):]),
		nothing("the name between different quotation marks", "import * as $ from \"caravan-rpc/generated';\n"),
		nothing("the name between backticks", "import * as $ from `caravan-rpc/generated`;\n"),
		nothing("the name with a longer path", "import * as $ from \"caravan-rpc/generated/x\";\n"),
		nothing("the name with a longer start", "import * as $ from \"x-caravan-rpc/generated\";\n"),
		nothing("the name written with an escape", "import * as $ from \"caravan-rpc/gen\\u0065rated\";\n"+provider[len(importStatement):]),
		nothing("the name at the end of the file with no closing mark", "\"caravan-rpc/generated"),
		nothing("the name at the start with no opening mark", "caravan-rpc/generated\""),
		nothing("a minified file", strings.Repeat("var a=function(){return 1};", 1000)),
	} {
		t.Run(r.name, func(t *testing.T) {
			for _, lang := range []source.Language{TypeScript(), JavaScript()} {
				if got := lang.Recognize([]byte(r.src)); !reflect.DeepEqual(got, source.File{}) {
					t.Errorf("%s: got\n%s", lang.Name, show(got))
				}
			}
		})
	}
}

func notGenerated(at source.Position) diag.Diagnostic {
	return source.NotGenerated(at, generatedPackage)
}

func TestNotGenerated(t *testing.T) {
	// The package is named, but not by a generated module's head: one
	// warning at the first place it is named.
	const m = mention
	check(t, TypeScript(), []row{
		fails("the name in a comment", "// "+m+"\nexport const x = 1;\n", m, notGenerated),
		fails("the name in a block comment", "/* "+m+" */\nexport const x = 1;\n", m, notGenerated),
		fails("the name in a string", "const s = "+m+";\n", m, notGenerated),
		fails("the name in a string statement alone", m+"\n", m, notGenerated),
		fails("a second import", "import * as a from \"a\";\n"+provider, m, notGenerated),
		fails("a require", "const $ = require("+m+");\n", m, notGenerated),
		fails("a bundle that kept the import", "(function(){var $=require("+m+");var $pin=$.wagon("+fiveArguments+")})();\n", m, notGenerated),
		fails("a named import", "import { wagon } from "+m+";\n", m, notGenerated),
		fails("a default import", "import $ from "+m+";\n", m, notGenerated),
		fails("another namespace name", "import * as g from "+m+";\nconst $pin = g.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("an import of another package first", "import * as $ from \"other\";\n"+provider, m, notGenerated),
		fails("an import of a shorter name", "import * as $ from \"caravan-rpc/gen\";\n// "+m+"\n", m, notGenerated),
		fails("the const before the import", "const $pin = $.wagon("+fiveArguments+");\n"+importStatement, m, notGenerated),
		fails("let for const", importStatement+"let $pin = $.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("another name for the pin", importStatement+"const pin = $.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("another method", importStatement+"const $pin = $.other("+fiveArguments+");\n", m, notGenerated),
		fails("type arguments", importStatement+"const $pin = $.wagon<X>("+fiveArguments+");\n", m, notGenerated),
		fails("a method that starts like wagon", importStatement+"const $pin = $.wagons("+fiveArguments+");\n", m, notGenerated),
		fails("a pin that starts like $pin", importStatement+"const $pins = $.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("another name for the namespace", importStatement+"const $pin = $x.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("a statement between", importStatement+"foo();\nconst $pin = $.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("an export in front", "export "+provider, m, notGenerated),
		fails("a directive with no statement end", "\"use strict\" "+provider, m, notGenerated),
		fails("a directive with an escape outside the list", "\"use \\d\";\n"+provider, m, notGenerated),
		fails("a directive of raw bytes that are not UTF-8", "\"use \xff\";\n"+provider, m, notGenerated),
		fails("an import string of raw bytes that are not UTF-8", "import * as $ from \"caravan-rpc/generated\xff\";\n// "+m+"\n", m, notGenerated),
		fails("a shebang line that is not the first", "\n#!/usr/bin/env node\n"+provider, m, notGenerated),
		fails("no statement end after the import", "import * as $ from \"caravan-rpc/generated\" const $pin = $.wagon("+fiveArguments+");\n", m, notGenerated),
		fails("the file ends after the import", importStatement, m, notGenerated),
		fails("an import attribute", "import * as $ from \"caravan-rpc/generated\" with { type: \"x\" };\n", m, notGenerated),
		fails("a comment only", "// c\n// "+m+"\n", m, notGenerated),
		fails("a word with an escape for const", importStatement+"c\\u006fnst $pin = $.wagon("+fiveArguments+");\n", m, notGenerated),
	})
}
