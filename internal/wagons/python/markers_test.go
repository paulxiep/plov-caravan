package python

import (
	"testing"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

const sdk = "from caravan_rpc import wagon\n"

func TestPositions(t *testing.T) {
	runRows(t, []row{
		{name: "a decorator stands at its @", src: sdk + "\n\n@wagon\nclass A: ...\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{4, 1}}}}},
		{name: "a decorator in a module-level if is in module scope", src: sdk + "if True:\n    @wagon(description=None)\n    class A: ...\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{3, 5}}}}},
		{name: "a call statement stands at its first token", src: sdk + "class A: ...\nAlias = wagon(A)\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		{name: "a call that is not listed stands at the reference", src: sdk + "class A: ...\nx = [wagon(A)]\n",
			finds: []f{{3, 6, otherCall}}},
		{name: "a qualified call stands at its root name", src: "import caravan_rpc\ndef f(c):\n    return caravan_rpc.wagon(c)\n",
			finds: []f{{3, 12, otherCall}}},
		{name: "a bare reference stands at the reference", src: sdk + "print(wagon)\n",
			finds: []f{{2, 7, bareRef}}},
		{name: "a call in an f-string field is code", src: sdk + "class A: ...\nx = f\"{wagon(A)}\"\n",
			finds: []f{{3, 8, otherCall}}},
		{name: "a binding stands at its own statement in a one-line suite", src: sdk + "if True: x = 1; wagon = 2\n@wagon\nclass A: ...\n",
			finds: []f{{2, 17, notBound("wagon")}}},
		{name: "a decorated def binds at its def", src: sdk + "@cache\ndef wagon(): ...\n@wagon\nclass A: ...\n",
			finds: []f{{3, 1, notBound("wagon")}}},
		{name: "a use when nothing binds the name, a decorator at its @", src: "@wagon.attr\nclass A: ...\n",
			finds: []f{{1, 1, notBound("wagon")}}},
		{name: "a use when nothing binds the name, a call at its reference", src: "x = 1\ny = wagon(x)\n",
			finds: []f{{2, 5, notBound("wagon")}}},
		{name: "a decorator line on no statement", src: sdk + "if True:\n    @wagon\nx = 1\n",
			finds: []f{{3, 5, notOnCls}}},
		{name: "a malformed file reports its token and nothing else", src: sdk + "@wagon\nclass A: ...\nx = (\n",
			finds: []f{{4, 5, malformedAt(source.UnclosedBracket)}}},
		{name: "marker text in strings, comments and docstrings is no marker",
			src: "\"\"\"@wagon\nclass Doc: ...\n\"\"\"\n" + sdk + "EXAMPLE = \"@wagon(description=None)\"\n# @wagon\n# class C: ...\n"},
	})
}

func TestArguments(t *testing.T) {
	// Each row is one decorator on class C, after the import of the marker.
	ok := func(name, deco string, dsc *string) row {
		return row{name: name, src: sdk + deco + "\nclass C: ...\n", decls: []d{{source.Declares, "C", dsc, [][2]int{{2, 1}}}}}
	}
	bad := func(name, deco string, mk f) row {
		mk.line, mk.col = 2, 1
		return row{name: name, src: sdk + deco + "\nclass C: ...\n", finds: []f{mk}}
	}
	p := desc("a.interface.json")
	runRows(t, []row{
		ok("no arguments", "@wagon", nil),
		ok("empty arguments", "@wagon()", nil),
		ok("description None", "@wagon(description=None)", nil),
		ok("description None in parentheses", "@wagon(description=(None))", nil),
		ok("a literal in parentheses", `@wagon(description=("a.interface.json"))`, p),
		ok("a plain literal", `@wagon(description="a.interface.json")`, p),
		ok("adjacent literals in parentheses with a trailing comma", `@wagon(description=("a" ".interface" '.json'),)`, p),
		ok("u and r prefixes", `@wagon(description=u"a" R'.interface.json')`, p),
		ok("a raw literal keeps its backslash", `@wagon(description=r"a\b.interface.json")`, desc(`a\b.interface.json`)),
		ok("hex, unicode and octal escapes", `@wagon(description="\x61\u0062\U00000063\101.interface.json")`, desc("abcA.interface.json")),
		ok("a \\x escape above 0x7f is a code point", `@wagon(description="caf\xe9.interface.json")`, desc("café.interface.json")),
		ok("an unknown escape keeps its backslash", `@wagon(description="\q.interface.json")`, desc(`\q.interface.json`)),
		ok("a backslash at a line end joins the literal", "@wagon(description=\"a\\\n.interface.json\")", p),
		ok("a triple-quoted literal", `@wagon(description="""a.interface.json""")`, p),
		bad("a named escape", `@wagon(description="\N{BULLET}.interface.json")`, f{mk: badEscape("description")}),
		bad("a surrogate", `@wagon(description="\ud800.interface.json")`, f{mk: badEscape("description")}),
		bad("a code point past U+10FFFF", `@wagon(description="\U00110000.interface.json")`, f{mk: badEscape("description")}),
		bad("a truncated hex escape", `@wagon(description="a\x4.interface.json")`, f{mk: badEscape("description")}),
		bad("a bytes literal", `@wagon(description=b"a.interface.json")`, f{mk: notLiteral("description")}),
		bad("an f-string", `@wagon(description=f"a.interface.json")`, f{mk: notLiteral("description")}),
		bad("a name", `@wagon(description=PATH)`, f{mk: notLiteral("description")}),
		bad("an expression", `@wagon(description="a" + ".interface.json")`, f{mk: notLiteral("description")}),
		bad("a literal that is not UTF-8", "@wagon(description=\"\xff.interface.json\")", f{mk: notLiteral("description")}),
		bad("a description with no value", `@wagon(description=)`, f{mk: badForm}),
		bad("**x", `@wagon(**opts)`, f{mk: unpacked}),
		bad("**x of an inline dict", `@wagon(**{"description": None})`, f{mk: unpacked}),
		bad("*x", `@wagon(*args)`, f{mk: unpacked}),
		bad("a positional argument", `@wagon(C)`, f{mk: badForm}),
		bad("a walrus argument", `@wagon(x := 1)`, f{mk: badForm}),
		bad("an empty argument", `@wagon(,)`, f{mk: badForm}),
		bad("description twice", `@wagon(description=None, description=None)`, f{mk: repeated("description")}),
		bad("an unknown argument", `@wagon(color="red")`, f{mk: unknown("color")}),
		bad("local=True is retired", `@wagon(local=True)`, f{mk: retired("local")}),
		bad("local=False is retired", `@wagon(local=False)`, f{mk: retired("local")}),
		bad("local=X is retired", `@wagon(local=X)`, f{mk: retired("local")}),
		bad("local in parentheses is retired", `@wagon(local=(True))`, f{mk: retired("local")}),
		bad("malformed comes before not-literal", `@wagon(description=PATH, local=True)`, f{mk: retired("local")}),
		bad("malformed comes before unpacked", `@wagon(**opts, local=True)`, f{mk: retired("local")}),
		bad("of two malformed, the first in the text", `@wagon(color=1, local=True)`, f{mk: unknown("color")}),
		bad("a repeat comes before the value of the repeat", `@wagon(description=PATH, description=f"x")`, f{mk: repeated("description")}),
		bad("of two not-literal, the first in the text", `@wagon(description="\N{X}", **o)`, f{mk: badEscape("description")}),
		bad("of two not-literal, unpacking first in the text", `@wagon(**o, description="\N{X}")`, f{mk: unpacked}),
		bad("a call of the call", `@wagon()()`, f{mk: badForm}),
		bad("an attribute of the marker", `@wagon.attr`, f{mk: badForm}),
		bad("a subscript of the marker", `@wagon[0]`, f{mk: badForm}),
	})
}

func TestBindings(t *testing.T) {
	// rows bind wagon after the import and before a marked class; the one
	// warning stands at the binding's statement.
	prevents := func(name, binding string, line, col int) row {
		return row{name: name, src: sdk + binding + "\n@wagon\nclass C: ...\n", finds: []f{{line, col, notBound("wagon")}}}
	}
	listed := func(name, code string) row {
		lines := 2
		for _, c := range code {
			if c == '\n' {
				lines++
			}
		}
		return row{name: name, src: sdk + code + "\n@wagon\nclass C: ...\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{lines + 1, 1}}}}}
	}
	runRows(t, []row{
		prevents("an assignment", "wagon = 1", 2, 1),
		prevents("a tuple target", "a, wagon = 1, 2", 2, 1),
		prevents("a list target", "[a, wagon] = 1, 2", 2, 1),
		prevents("a starred target", "a, *wagon = 1, 2", 2, 1),
		prevents("a parenthesised target", "(wagon) = 1", 2, 1),
		prevents("a nested target", "a, (b, [wagon]) = 1, (2, [3])", 2, 1),
		prevents("a chained assignment", "a = wagon = 1", 2, 1),
		prevents("an annotated assignment", "wagon: int = 1", 2, 1),
		prevents("an augmented assignment", "wagon += 1", 2, 1),
		prevents("a for target", "for wagon in (): pass", 2, 1),
		prevents("an async for target, read as its tokens", "async for wagon in x: pass", 2, 1),
		prevents("a with target", "with open(p) as wagon: pass", 2, 1),
		prevents("a with target among parenthesised items", "with (open(p) as a, open(q) as wagon): pass", 2, 1),
		prevents("a with tuple target", "with x as (a, wagon): pass", 2, 1),
		prevents("an except target", "try:\n    pass\nexcept E as wagon:\n    pass", 4, 1),
		prevents("an except* target", "try:\n    pass\nexcept* E as wagon:\n    pass", 4, 1),
		prevents("a case capture", "match x:\n    case [1, wagon]:\n        pass", 3, 5),
		prevents("a case as capture", "match x:\n    case 1 as wagon:\n        pass", 3, 5),
		prevents("a case keyword-pattern capture", "match x:\n    case Point(x=wagon):\n        pass", 3, 5),
		prevents("a case mapping and star capture", "match x:\n    case {\"k\": [*wagon]}:\n        pass", 3, 5),
		prevents("del", "del wagon", 2, 1),
		prevents("def", "def wagon(): pass", 2, 1),
		prevents("class", "class wagon: pass", 2, 1),
		prevents("import", "import wagon", 2, 1),
		prevents("a dotted import", "import wagon.cars", 2, 1),
		prevents("an import as", "import trains as wagon", 2, 1),
		prevents("the package imported as the marker's name", "import caravan_rpc as wagon", 2, 1),
		prevents("from another module", "from trains import wagon", 2, 1),
		prevents("a relative import", "from . import wagon", 2, 1),
		prevents("a relative import of a module", "from .markers import wagon", 2, 1),
		prevents("a submodule of the SDK", "from caravan_rpc.testing import wagon", 2, 1),
		prevents("a star import from another module", "from trains import *", 2, 1),
		prevents("a type alias", "type wagon = int", 2, 1),
		prevents("a walrus in module scope", "(wagon := 1)", 2, 1),
		prevents("a walrus at any depth", "def f():\n    if (wagon := 1):\n        pass", 3, 5),
		prevents("a walrus in a comprehension in a function", "def f(xs):\n    return [wagon := x for x in xs]", 3, 5),
		prevents("global at any depth", "def f():\n    global wagon", 3, 5),
		prevents("global in module scope", "global wagon", 2, 1),
		prevents("the first of two bindings", "for wagon in (): pass\nwagon = 1", 2, 1),
		listed("an ordinary local assignment stays in its function", "def f():\n    wagon = print"),
		listed("a bare annotation binds nothing", "wagon: int"),
		listed("a bare annotation of the SDK's attribute changes nothing", "import caravan_rpc\ncaravan_rpc.wagon: object"),
		listed("a parameter stays in its function", "def f(wagon):\n    return wagon"),
		listed("a comprehension variable stays in its comprehension", "x = [wagon for wagon in ()]"),
		listed("a lambda parameter stays in its lambda", "g = lambda wagon: wagon"),
		listed("a class attribute stays in its class", "class K:\n    wagon = 1"),
		listed("a nonlocal stays in its function", "def f():\n    wagon = 1\n    def g():\n        nonlocal wagon"),
		listed("an import inside a function stays there", "def f():\n    from trains import wagon"),
		listed("the SDK's star import", "from caravan_rpc import *"),
		listed("the import repeated", "from caravan_rpc import wagon"),
		listed("an attribute of another module", "trains.wagon = 1"),
		{name: "the import in a parenthesised list with as wagon",
			src:   "from caravan_rpc import (\n    client,\n    wagon as wagon,\n)\n@wagon\nclass C: ...\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{5, 1}}}}},
		{name: "import caravan_rpc.x binds caravan_rpc", src: "import caravan_rpc.testing\n@caravan_rpc.wagon\nclass C: ...\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{2, 1}}}}},
		{name: "an alias of the package", src: "import caravan_rpc as rpc\n@rpc.wagon()\nclass C: ...\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{2, 1}}}}},
		{name: "the package imported as wagon, used as a package", src: "import caravan_rpc as wagon\nwagon.provide(x)\n@wagon.wagon\nclass C: ...\n@wagon.wagon(description=None)\nclass D: ...\nclass E: ...\nwagon.wagon(E)\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{3, 1}}}, {source.Declares, "D", nil, [][2]int{{5, 1}}}, {source.Declares, "E", nil, [][2]int{{8, 1}}}}},
		{name: "the package imported as wagon is not the marker", src: "import caravan_rpc as wagon\n@wagon\nclass C: ...\n",
			finds: []f{{1, 1, notBound("wagon")}}},
		{name: "the package imported as wagon, one use right and one wrong", src: "import caravan_rpc as wagon\n@wagon.wagon\nclass C: ...\n@wagon\nclass D: ...\n",
			decls: []d{{source.Declares, "C", nil, [][2]int{{2, 1}}}}, finds: []f{{1, 1, notBound("wagon")}}},
		{name: "the marker and the package both bound to wagon: one warning for both uses", src: "from caravan_rpc import wagon\nimport caravan_rpc as wagon\n@wagon\nclass C: ...\n@wagon.wagon\nclass D: ...\n",
			finds: []f{{1, 1, notBound("wagon")}}},
		{name: "the package imported as wagon, then patched", src: "import caravan_rpc as wagon\n(wagon).wagon = None\n@wagon.wagon\nclass C: ...\n",
			finds: []f{{2, 1, notBound("wagon")}}},
		{name: "the package imported as wagon only inside a function", src: "def f():\n    import caravan_rpc as wagon\n    wagon.provide(x)\n"},
		{name: "the marker is bound and wagon.wagon is a bad form of it", src: sdk + "@wagon.wagon\nclass C: ...\n",
			finds: []f{{2, 1, badForm}}},
		{name: "an alias rebound", src: "import caravan_rpc as rpc\nrpc = None\n@rpc.wagon\nclass C: ...\n",
			finds: []f{{2, 1, notBound("rpc")}}},
		{name: "an alias of a submodule is another binding", src: "import caravan_rpc as rpc\nimport caravan_rpc.testing as rpc\n@rpc.wagon\nclass C: ...\n",
			finds: []f{{2, 1, notBound("rpc")}}},
		{name: "a renamed marker is warned at the import and not followed", src: "from caravan_rpc import wagon as seam\n@seam\nclass C: ...\n",
			finds: []f{{1, 1, renamed("seam")}}},
		{name: "a renamed marker inside a function and in a list", src: "def f():\n    from caravan_rpc import (client, wagon as w2)\n",
			finds: []f{{2, 5, renamed("w2")}}},
		{name: "a root not established makes its decorator another decorator", src: "import caravan_rpc\nfrom caravan_rpc import wagon\ncaravan_rpc = None\n@wagon\n@caravan_rpc.wagon\nclass C: ...\n",
			finds: []f{{3, 1, notBound("caravan_rpc")}, {4, 1, otherDecorator("C")}}},
		{name: "a nested marker under a rebinding gives only the identity warning", src: sdk + "wagon = print\ndef build():\n    @wagon(description=1)\n    class Inner: ...\n",
			finds: []f{{2, 1, notBound("wagon")}}},
	})
}

// patched is a file with all three roots used: each R.wagon write appended
// to it withholds every marker, with one warning per root at the write.
const patched = "import caravan_rpc\nimport caravan_rpc as rpc\nfrom caravan_rpc import wagon\n\n\n@wagon\nclass A: ...\n\n\n@rpc.wagon\nclass B: ...\n\n\n@caravan_rpc.wagon\nclass C: ...\n"

func TestAttributeWrites(t *testing.T) {
	writes := func(name, code string, line, col int) row {
		return row{name: name, src: patched + code + "\n", finds: []f{
			{line, col, notBound("wagon")}, {line, col, notBound("rpc")}, {line, col, notBound("caravan_rpc")}}}
	}
	all := []d{
		{source.Declares, "A", nil, [][2]int{{6, 1}}},
		{source.Declares, "B", nil, [][2]int{{10, 1}}},
		{source.Declares, "C", nil, [][2]int{{14, 1}}},
	}
	runRows(t, []row{
		{name: "the control: no write", src: patched, decls: all},
		writes("an assignment through caravan_rpc", "caravan_rpc.wagon = None", 16, 1),
		writes("an assignment through an alias", "rpc.wagon = rpc.wagon", 16, 1),
		writes("a deletion through caravan_rpc", "del caravan_rpc.wagon", 16, 1),
		writes("a deletion through an alias", "del rpc.wagon", 16, 1),
		writes("an annotated assignment", "rpc.wagon: object = None", 16, 1),
		writes("an augmented assignment", "caravan_rpc.wagon += 1", 16, 1),
		writes("a for target", "for rpc.wagon in (): pass", 16, 1),
		writes("in a tuple target", "x, caravan_rpc.wagon = 1, 2", 16, 1),
		writes("in a called function", "def patch():\n    rpc.wagon = None\n\n\npatch()", 17, 5),
		writes("in a function never called", "def patch():\n    caravan_rpc.wagon = None", 17, 5),
		writes("through an alias imported inside a function", "def patch():\n    import caravan_rpc as inner\n    del inner.wagon", 18, 5),
		writes("with the base in parentheses", "(rpc).wagon = None", 16, 1),
		writes("with the base in two pairs, deleted", "del ((rpc)).wagon", 16, 1),
		writes("with the whole target in parentheses", "(rpc.wagon) = None", 16, 1),
		writes("in parentheses at every level, over lines", "((\n    (caravan_rpc)\n    .wagon\n)) = None", 16, 1),
		writes("in parentheses inside a tuple target", "(x, (rpc).wagon) = 1, 2", 16, 1),
		writes("in parentheses as a for target", "for (rpc).wagon in (): pass", 16, 1),
		writes("in parentheses as a with target", "with x as (rpc).wagon: pass", 16, 1),
		writes("in parentheses in a function never called", "def patch():\n    del ((rpc)).wagon", 17, 5),
		writes("in parentheses through an alias imported inside a function", "def patch():\n    import caravan_rpc as inner\n    (inner).wagon = None", 18, 5),
		{name: "a local assignment in parentheses in a function", src: patched + "def f():\n    (wagon) = print\n    (rpc) = None\n", decls: all},
		{name: "an attribute of an operand in parentheses is not the module's", src: patched + "(x, rpc).wagon = None\n(rpc or x).wagon = None\nf(rpc).wagon = None\n(rpc.client).wagon = None\n", decls: all},
		{name: "a bare annotation in parentheses", src: patched + "(rpc).wagon: object\n", decls: all},
		{name: "a write through the marker writes nothing of the module", src: patched + "(rpc.wagon).note = 1\n", decls: all,
			finds: []f{{16, 2, bareRef}}},
		{name: "an ordinary local assignment in a function", src: patched + "def f():\n    wagon = print\n    rpc = None\n", decls: all},
		{name: "an attribute of another module", src: patched + "trains.wagon = None\n", decls: all},
		{name: "a write is not a use: an unused root gets no warning",
			src:   "import caravan_rpc as rpc\nfrom caravan_rpc import wagon\n\n\n@wagon\nclass Ledger: ...\n\n\ndel rpc.wagon\n",
			finds: []f{{9, 1, notBound("wagon")}}},
	})
}

func TestUses(t *testing.T) {
	// Files that do not import the SDK: a name counts as a use of the
	// module's name only where Python would read the module's name.
	silent := func(name, src string) row { return row{name: name, src: src} }
	runRows(t, []row{
		silent("a parameter", "def couple(wagon):\n    return wagon.next\n"),
		silent("an attribute", "train.wagon = 1\nprint(train.wagon)\n"),
		silent("a keyword argument name", "make(wagon=1)\n"),
		silent("a local variable", "def f():\n    wagon = 1\n    return wagon(2)\n"),
		silent("a variable a function only annotates", "def f():\n    wagon: int\n    return wagon\n"),
		silent("a variable of a comprehension", "x = [wagon for wagon in train]\n"),
		silent("a lambda parameter", "f = lambda wagon: wagon\n"),
		silent("a class attribute read after it is bound", "class Train:\n    wagon = 1\n    first = wagon\n"),
		silent("a parameter read in a nested function", "def outer(wagon):\n    def inner():\n        return wagon\n"),
		silent("a nested function's decorator from its parameter", "def deco(wagon):\n    @wagon\n    class W: ...\n"),
		silent("a binding never used", "wagon = Wagon()\n"),
		silent("an import never used", "from trains import wagon\n"),
		silent("another attribute of the package", "x = caravan_rpc.client\n"),
		{name: "a module name bound by something else and used", src: "wagon = Wagon()\nwagon.couple()\n",
			finds: []f{{1, 1, notBound("wagon")}}},
		{name: "a qualified marker with its package in parentheses is not lost", src: "import caravan_rpc as rpc\n@(rpc).wagon\nclass A: ...\nclass B: ...\n(rpc).wagon(B)\nseam = ((rpc)).wagon\n",
			finds: []f{{2, 3, bareRef}, {5, 2, otherCall}, {6, 10, bareRef}}},
		{name: "a read of an unbound name", src: "print(wagon)\n", finds: []f{{1, 7, notBound("wagon")}}},
		{name: "a function reading the module's name", src: "def f():\n    return wagon\n", finds: []f{{2, 12, notBound("wagon")}}},
		{name: "a parameter's default is read outside the function", src: "def f(wagon=wagon): pass\n", finds: []f{{1, 13, notBound("wagon")}}},
		{name: "a comprehension's first iterable is read outside it", src: "x = [w for wagon in wagon]\n", finds: []f{{1, 21, notBound("wagon")}}},
		{name: "a qualified call with no import", src: "caravan_rpc.wagon(X)\n", finds: []f{{1, 1, notBound("caravan_rpc")}}},
		{name: "an SDK import only inside a function establishes nothing", src: "def f():\n    from caravan_rpc import wagon\n    @wagon\n    class X: ...\n",
			finds: []f{{3, 5, notBound("wagon")}}},
		{name: "an SDK alias only inside a function establishes nothing", src: "def f():\n    import caravan_rpc as q\n    @q.wagon\n    class X: ...\n",
			finds: []f{{3, 5, notBound("q")}}},
		{name: "a global declared in a function makes its reads global", src: "def f():\n    global wagon\n    return wagon\n",
			finds: []f{{2, 5, notBound("wagon")}}},
		{name: "a global declared in a function that only assigns is no use", src: "def f():\n    global wagon\n    wagon = 1\n"},
	})
}
