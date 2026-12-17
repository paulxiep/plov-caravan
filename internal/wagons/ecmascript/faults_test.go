package ecmascript

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

func badForm(at source.Position) diag.Diagnostic { return source.BadForm(at) }

func malformed(reason string) func(source.Position) diag.Diagnostic {
	return func(at source.Position) diag.Diagnostic { return source.Malformed(at, "TypeScript", reason) }
}

func notLiteral(argument string) func(source.Position) diag.Diagnostic {
	return func(at source.Position) diag.Diagnostic { return source.NotLiteral(at, argument) }
}

func badEscape(argument string) func(source.Position) diag.Diagnostic {
	return func(at source.Position) diag.Diagnostic { return source.BadEscape(at, argument) }
}

// TestStatementEnds: what may follow the call's closing parenthesis.
func TestStatementEnds(t *testing.T) {
	call := importStatement + "const $pin = $.wagon(" + fiveArguments + ")"
	ok := func(name, tail string) row { return declares(name, call+tail, marker) }
	bad := func(name, tail string) row { return fails(name, call+tail, marker, badForm) }
	check(t, TypeScript(), []row{
		ok("a semicolon", ";"),
		ok("the end of the file", ""),
		ok("only a comment before the end of the file", " // end"),
		ok("a semicolon and then anything", "; (x)\n\"never closed"),
		ok("a line feed and export", "\nexport const x = 1;"),
		ok("a line feed and a word", "\nfunction f() {}"),
		ok("a line feed, a comment and a word", "\n// next\nexport {}"),
		ok("a line comment and a word", " // next\nexport {}"),
		ok("a block comment with a line feed and a word", " /*\n*/ export {}"),
		ok("a line feed and a word that starts with in", "\ninternal()"),
		ok("a line feed and a word that starts with instanceof", "\ninstanceofx()"),
		ok("a line feed and a word outside ASCII", "\nπ()"),
		ok("a line feed and a word that starts with $", "\n$x"),
		bad("a word on the same line", " export {}"),
		bad("a block comment and a word on the same line", " /* c */ export {}"),
		bad("a line feed and an opening parenthesis", "\n(x)"),
		bad("a line feed and a dot", "\n.then()"),
		bad("a line feed and an opening bracket", "\n[0]"),
		bad("a line feed and a backtick", "\n`x`"),
		bad("a line feed and in", "\nin x"),
		bad("a line feed and instanceof", "\ninstanceof X"),
		bad("a line feed and an operator", "\n+ 1"),
		bad("a line feed and a slash", "\n/ 2"),
		bad("a line feed and a comma", "\n, 2"),
		bad("a line feed and a closing brace", "\n}"),
		bad("a line feed and a number", "\n1"),
		bad("a line feed and a string", "\n\"x\""),
		bad("a dot on the same line", ".then()"),
		bad("a comma", ", x"),
		// Row 1 first: what the head reads to find the end can be damaged.
		fails("a comment that is not closed after the call", call+" /* never closed", "/* never", malformed("a comment is not closed")),
		fails("a comment that is not closed after a fault is not seen", importStatement+"const $pin = $.wagon(1) /* never closed", marker, notLiteral("form")),
	})
}

// TestDamagedHeads: a string or a block comment opened within the head and
// not closed is the only thing reported, at its opening.
func TestDamagedHeads(t *testing.T) {
	unclosedString := malformed("a string is not closed")
	unclosedComment := malformed("a comment is not closed")
	check(t, TypeScript(), []row{
		fails("a comment before the import", "/* never closed\n"+provider, "/* never", unclosedComment),
		fails("a comment between the tokens of the import", "import /* never closed\n* as $ from \"caravan-rpc/generated\";\n", "/* never", unclosedComment),
		fails("a comment after the import", importStatement+"/* never closed\nconst $pin = $.wagon("+fiveArguments+");\n", "/* never", unclosedComment),
		fails("a comment in the arguments", importStatement+"const $pin = $.wagon("+fiveArguments+" /* never closed);\n", "/* never", unclosedComment),
		fails("a directive that is not closed", "\"use strict\n"+provider, "\"use strict", unclosedString),
		fails("a directive that ends the file", "// "+mention+"\n'use strict", "'use strict", unclosedString),
		fails("a directive with an escaped line feed", "\"use \\\nstrict\";\n"+provider, "\"use", unclosedString),
		fails("a string argument that is not closed", importStatement+"const $pin = $.wagon(\"ts\", \"billing.interface.json\", \"Billing\", \"1.4.0\", \"sha256:abc);\n", "\"sha256", unclosedString),
		fails("a string argument that is not closed, the count wrong too", importStatement+"const $pin = $.wagon(\"ts\", \"x\n", "\"x", unclosedString),
		fails("a template literal that is not closed is not seen: the first fault decides", importStatement+"const $pin = $.wagon(`x\n", marker, notLiteral("form")),
		fails("a string that is not closed after the first fault is not seen", importStatement+"const $pin = $.wagon(\"ts\", f(\"x), 1);\n", marker, notLiteral("description")),
		fails("an escape that ends the file", importStatement+"const $pin = $.wagon(\"ts\\", "\"ts", unclosedString),
		fails("the mention behind an unclosed comment", "/* \"caravan-rpc/generated\"\n", "/*", unclosedComment),
		// The head ends where it stops matching: what follows is not read.
		fails("a mismatch before a string that is not closed", "// "+mention+"\nimport x from \"a\"; \"never closed", mention, notGenerated),
		fails("a mismatch before a comment that is not closed", "// "+mention+"\nexport {}; /* never closed", mention, notGenerated),
	})
}

// TestArgumentFaults: the arguments are read left to right and the first fault,
// of either code, decides; then the end of the statement; then the output
// form (rows 5 and 6).
func TestArgumentFaults(t *testing.T) {
	with := func(arguments string) string { return module("wagon", arguments) }
	std := []string{`"ts"`, `"billing.interface.json"`, `"Billing"`, `"1.4.0"`, `"sha256:abc"`}
	replace := func(i int, v string) string {
		a := append([]string(nil), std...)
		a[i] = v
		return with(strings.Join(a, ", "))
	}
	check(t, TypeScript(), []row{
		// A call that is not five arguments.
		fails("no arguments", with(""), marker, badForm),
		fails("one argument", with(`"ts"`), marker, badForm),
		fails("one argument and a comma", with(`"ts",`), marker, badForm),
		fails("four arguments", with(`"ts", "a.interface.json", "A", "1.0.0"`), marker, badForm),
		fails("four arguments and a comma", with(`"ts", "a.interface.json", "A", "1.0.0",`), marker, badForm),
		fails("six arguments", with(fiveArguments+`, "x"`), marker, badForm),
		fails("six arguments and a comma", with(fiveArguments+`, "x",`), marker, badForm),
		fails("two trailing commas", with(fiveArguments+",,"), marker, badForm),
		fails("a comma first", with(`, `+fiveArguments), marker, badForm),
		fails("an empty argument between", with(`"ts",, "billing.interface.json", "Billing", "1.4.0", "sha256:abc"`), marker, badForm),
		declares("a comment is not an argument", with(`"ts", "billing.interface.json", "Billing", "1.4.0", /* c */ "sha256:abc", /* d */`), marker),
		fails("a list that is not closed", importStatement+"const $pin = $.wagon("+fiveArguments, marker, badForm),
		fails("a list closed by a bracket", importStatement+"const $pin = $.wagon("+fiveArguments+"]", marker, notLiteral("digest")),
		fails("a bracket opened where an argument starts", with(`"ts", f(]), "A", "1.0.0", "d"`), marker, notLiteral("description")),
		fails("the first fault decides, not the count", with(`x, y`), marker, notLiteral("form")),
		fails("an escape in the first argument decides, not the count", with(`"\d", "b"`), marker, badEscape("form")),
		fails("an argument fault decides, not the statement end", importStatement+"const $pin = $.wagon(x, y, z, a, b) export", marker, notLiteral("form")),
		// An argument that is not one plain string.
		fails("a name for the form", replace(0, "x"), marker, notLiteral("form")),
		fails("a number for the path", replace(1, "1"), marker, notLiteral("description")),
		fails("a template literal for the name", replace(2, "`Billing`"), marker, notLiteral("name")),
		fails("a call for the version", replace(3, `v("1.4.0")`), marker, notLiteral("version")),
		fails("a concatenation for the digest", replace(4, `"sha256:" + "abc"`), marker, notLiteral("digest")),
		fails("a parenthesized string", replace(2, `("Billing")`), marker, notLiteral("name")),
		fails("an array", replace(2, `["Billing"]`), marker, notLiteral("name")),
		fails("an object with commas", replace(2, `{ a: "x", b: "y" }`), marker, notLiteral("name")),
		fails("a spread", replace(2, `..."Billing"`), marker, notLiteral("name")),
		fails("a string followed by a comment and a name", replace(2, `"Billing" /* c */ x`), marker, notLiteral("name")),
		fails("a string followed by as const", replace(0, `"ts" as const`), marker, notLiteral("form")),
		fails("a regular expression", replace(1, `/a,b/`), marker, notLiteral("description")),
		fails("the end of the file after a string", importStatement+"const $pin = $.wagon(\"ts\"", marker, badForm),
		fails("the end of the file after a comma", importStatement+"const $pin = $.wagon(\"ts\",", marker, badForm),
		fails("a call with commas and strings in its own brackets", replace(1, `f("a,b", [1, 2], { c: ")" })`), marker, notLiteral("description")),
		fails("a template literal with a comma and a bracket", replace(1, "`a,)`"), marker, notLiteral("description")),
		fails("a non-literal on the right beats a form that is wrong", with(`"x", "a.interface.json", "A", "1.0.0", d`), marker, notLiteral("digest")),
		fails("the first of two values that are not literals", with(`"ts", "a.interface.json", "A", v, w`), marker, notLiteral("version")),
		fails("a form that is not a literal", with(`x, "a.interface.json", "A", "1.0.0", "d"`), marker, notLiteral("form")),
		fails("an escape on the left of a name", with(`"ts", "a\d.interface.json", x, "1.0.0", "d"`), marker, badEscape("description")),
		fails("an escape for the form", replace(0, `"t\d"`), marker, badEscape("form")),
		fails("an escape for the path", replace(1, `"a\0.interface.json"`), marker, badEscape("description")),
		fails("an escape outside the list in the digest", replace(4, `"sha256:\u12"`), marker, badEscape("digest")),
		fails("a name before an escape", with(`"ts", x, "A\d", "1.0.0", "d"`), marker, notLiteral("description")),
		// A string whose bytes are not UTF-8 counts as one with an escape outside the list.
		fails("raw bytes that are not UTF-8 in the form", replace(0, "\"\xff\xc3\""), marker, badEscape("form")),
		fails("raw bytes that are not UTF-8 in the path", replace(1, "\"a\xff.interface.json\""), marker, badEscape("description")),
		fails("raw bytes that are not UTF-8 in the name", replace(2, "\"Bill\xc3\""), marker, badEscape("name")),
		fails("raw bytes that are not UTF-8 in the version", replace(3, "\"1.\xed\xa0\x80\""), marker, badEscape("version")),
		fails("raw bytes that are not UTF-8 in the digest", replace(4, "\"sha256:\xff\xc3\""), marker, badEscape("digest")),
		fails("an earlier fault wins over raw bytes", with("x, \"\xff\", \"A\", \"1\", \"d\""), marker, notLiteral("form")),
		fails("raw bytes win over a later fault", with("\"ts\", \"\xff\", x, \"1\", \"d\""), marker, badEscape("description")),
		{name: "text outside ASCII that is UTF-8 is read", src: replace(2, "\"Café\""), at: marker, facts: [4]string{"", "Café", "", ""}},
		// Rows 5 and 6.
		fails("an output form that is neither", replace(0, `"tsx"`), marker, func(at source.Position) diag.Diagnostic { return source.OtherForm(at, "tsx") }),
		fails("an output form in capitals", replace(0, `"TS"`), marker, func(at source.Position) diag.Diagnostic { return source.OtherForm(at, "TS") }),
		fails("an empty output form", replace(0, `""`), marker, func(at source.Position) diag.Diagnostic { return source.OtherForm(at, "") }),
		fails("the JavaScript form in a TypeScript file", replace(0, `"js"`), marker, source.RenamedModule),
		fails("the JavaScript form in a TypeScript file, a caller", module("caller", strings.Replace(fiveArguments, `"ts"`, `"js"`, 1)), marker, source.RenamedModule),
	})
	check(t, JavaScript(), []row{
		fails("the TypeScript form in a JavaScript file", provider, marker, source.CompiledCopy),
		fails("the TypeScript form in a JavaScript file, a caller", module("caller", fiveArguments), marker, source.CompiledCopy),
		fails("an output form that is neither", replace(0, `"tsx"`), marker, func(at source.Position) diag.Diagnostic { return source.OtherForm(at, "tsx") }),
		declares("the JavaScript form", replace(0, `"js"`), marker),
	})
}
