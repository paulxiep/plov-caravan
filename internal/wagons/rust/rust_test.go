package rust

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// row is one source text and the whole File it must give. Positions are
// written as line and column; the offset of a declaration's marker is
// computed from the text.
type row struct {
	name  string
	src   string
	decls []decl
	finds []diag.Diagnostic
}

type decl struct {
	role    source.Role
	name    string
	desc    *string
	markers []source.Position
	stated  bool // an empty name that the marker states
}

func pos(line, column int) source.Position { return source.Position{Line: line, Column: column} }

func declares(name string, desc *string, markers ...source.Position) decl {
	return decl{role: source.Declares, name: name, desc: desc, markers: markers}
}

func calls(desc string, markers ...source.Position) decl {
	return decl{role: source.Calls, desc: &desc, markers: markers}
}

func str(s string) *string { return &s }

// offset returns the offset of a line and column of src.
func offset(src string, p source.Position) int {
	off := 0
	for range p.Line - 1 {
		off += strings.IndexByte(src[off:], '\n') + 1
	}
	return off + p.Column - 1
}

func check(t *testing.T, rows []row) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			want := source.File{Findings: r.finds}
			for _, d := range r.decls {
				x := source.Declaration{Role: d.role, Name: d.name, Unnamed: d.name == "" && !d.stated, Description: d.desc}
				for _, m := range d.markers {
					m.Offset = offset(r.src, m)
					x.Markers = append(x.Markers, m)
				}
				want.Declarations = append(want.Declarations, x)
			}
			got := recognize([]byte(r.src))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got\n%s\nwant\n%s", show(got), show(want))
			}
		})
	}
}

func show(f source.File) string {
	var b strings.Builder
	for _, d := range f.Declarations {
		desc := "<nil>"
		if d.Description != nil {
			desc = *d.Description
		}
		fmt.Fprintf(&b, "  %s %q unnamed=%v %q %+v\n", d.Role, d.Name, d.Unnamed, desc, d.Markers)
	}
	for _, x := range f.Findings {
		fmt.Fprintf(&b, "  %s %d:%d %s | %s\n", x.Code, x.Line, x.Column, x.Message, x.Hint)
	}
	return b.String()
}

const use = "use caravan_rpc::wagon;\n"

func TestPositions(t *testing.T) {
	check(t, []row{
		{name: "attributes, doc comments and visibility may stand between marker and trait",
			src:   use + "#[wagon]\n/// Doc.\n#[allow(dead_code)]\n/** More. */\npub(crate) trait A {}\n",
			decls: []decl{declares("A", nil, pos(2, 1))}},
		{name: "pub(in path) visibility",
			src:   use + "#[wagon] pub(in crate::x) trait A {}\n",
			decls: []decl{declares("A", nil, pos(2, 1))}},
		{name: "a raw trait identifier is given without r#",
			src:   use + "#[wagon]\ntrait r#Ledger {}\n",
			decls: []decl{declares("Ledger", nil, pos(2, 1))}},
		{name: "a marker before a struct and a module is not on a trait, one warning per item",
			src:   use + "#[wagon]\n#[wagon]\nstruct S;\n#[wagon]\nmod m {}\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1)), source.NotOnTrait(pos(5, 1))}},
		{name: "a marker before a function, an enum, an impl and a use is not on a trait",
			src: use + "#[wagon] fn f() {}\n#[wagon] enum E {}\n#[wagon] impl S {}\n#[wagon] use x::y;\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1)), source.NotOnTrait(pos(3, 1)),
				source.NotOnTrait(pos(4, 1)), source.NotOnTrait(pos(5, 1))}},
		{name: "unsafe trait and auto trait are not on a trait",
			src:   use + "#[wagon]\npub unsafe trait A {}\n#[wagon]\nauto trait B {}\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1)), source.NotOnTrait(pos(4, 1))}},
		{name: "a raw identifier trait is not the keyword",
			src:   use + "#[wagon]\nstruct r#trait;\n#[wagon] r#trait A {}\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1)), source.NotOnTrait(pos(4, 1))}},
		{name: "a marker at the end of the file is not on a trait",
			src:   use + "#[wagon]",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1))}},
		{name: "an inner attribute of the file and of a module is not on a trait",
			src:   "#![wagon]\n" + use + "mod m {\n    #![caravan_rpc::wagon(local)]\n}\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(1, 1)), source.NotOnTrait(pos(4, 5))}},
		{name: "a marker on a field, in a const block and in a closure is in a block",
			src:   use + "struct S {\n    #[wagon]\n    f: u8,\n}\nconst _: () = {\n    #[wagon] trait A {}\n};\nfn f() {\n    let c = || {\n        #[wagon] trait B {}\n    };\n}\n",
			finds: []diag.Diagnostic{source.InBlock(pos(3, 5)), source.InBlock(pos(7, 5)), source.InBlock(pos(11, 9))}},
		{name: "a trait in a module inside a function is in a block",
			src:   use + "fn f() {\n    mod inner {\n        #[wagon]\n        pub trait A {}\n    }\n}\n",
			finds: []diag.Diagnostic{source.InBlock(pos(4, 9))}},
		{name: "an inner attribute in a function is in a block",
			src:   use + "fn f() {\n    #![wagon]\n}\n",
			finds: []diag.Diagnostic{source.InBlock(pos(3, 5))}},
		{name: "a run of markers in a block is one warning",
			src:   use + "impl S {\n    #[wagon]\n    #[caravan_rpc::wagon]\n    fn f() {}\n}\n",
			finds: []diag.Diagnostic{source.InBlock(pos(3, 5))}},
		{name: "include_interface! in a function, an impl and an expression is in a block",
			src:   "fn f() {\n    caravan_rpc::include_interface!(\"a.interface.json\");\n}\nimpl S {\n    caravan_rpc::include_interface!(\"a.interface.json\");\n}\nconst X: u8 = caravan_rpc::include_interface!(\"a.interface.json\");\n",
			finds: []diag.Diagnostic{source.InBlock(pos(2, 5)), source.InBlock(pos(5, 5)), source.InBlock(pos(7, 15))}},
		{name: "macro_rules, macro and invocation bodies are macro bodies",
			src: use + "macro_rules! m {\n    () => {\n        #[wagon]\n        trait A {}\n    };\n}\nmacro n($x:ident) {\n    #[cfg_attr(x, wagon)] trait B {}\n}\ncfg_if::cfg_if! {\n    if #[cfg(x)] {\n        #[wagon] trait C {}\n    }\n}\nother!(caravan_rpc::include_interface!(\"a.interface.json\"));\nfn f() {\n    m![\n        #[wagon] trait D {}\n    ];\n}\n",
			finds: []diag.Diagnostic{source.InMacro(pos(4, 9)), source.InMacro(pos(9, 5)), source.InMacro(pos(13, 9)),
				source.InMacro(pos(16, 8)), source.InMacro(pos(19, 9))}},
		{name: "a macro defined in a function has a macro body",
			src:   use + "fn f() {\n    macro m() {\n        #[wagon] trait A {}\n    }\n}\n",
			finds: []diag.Diagnostic{source.InMacro(pos(4, 9))}},
		{name: "a marker after $crate in a macro body is another crate's path",
			src: "macro_rules! m {\n    () => { $crate::include_interface!(\"a\"); #[$crate::wagon] trait A {} };\n}\n"},
		{name: "include_interface! after attributes in a module, with and without a semicolon",
			src:   "#[cfg(x)]\ncaravan_rpc::include_interface!(\"a.interface.json\")\nmod m {\n    caravan_rpc::include_interface! { \"b.interface.json\" }\n    pub trait T {}\n}\n",
			decls: []decl{declares("", str("a.interface.json"), pos(2, 1)), declares("", str("b.interface.json"), pos(4, 5))}},
		{name: "a marker on an include_interface! item is not on a trait; the item still declares",
			src:   use + "#[wagon]\ncaravan_rpc::include_interface!(\"a.interface.json\");\n",
			decls: []decl{declares("", str("a.interface.json"), pos(3, 1))},
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1))}},
		{name: "items after a function, a const, a static and a type are direct items",
			src:   use + "pub const fn f() -> [u8; 2] { [0; 2] }\nconst C: S = S { a: 1 };\nstatic X: u8 = 0;\ntype T = [u8; 1];\nunsafe extern \"C\" {}\n#[wagon] trait A {}\n",
			decls: []decl{declares("A", nil, pos(7, 1))}},
		{name: "a use with no semicolon takes nothing after it, in a module and in a block",
			src:   use + "use x::{y, z}\n#[wagon] trait A {}\nfn f() {\n    use x::y\n    #[wagon] trait B {}\n}\n",
			decls: []decl{declares("A", nil, pos(3, 1))},
			finds: []diag.Diagnostic{source.InBlock(pos(6, 5))}},
		{name: "markers in strings, comments and doc comments are never markers",
			src: "//! #[wagon]\n// #[wagon]\n/* #[wagon] trait A {} */\n/// caravan_rpc::include_interface!(\"a\");\nconst S: &str = \"#[wagon] trait B {}\";\nconst R: &str = r#\"caravan_rpc::include_interface!(\"a\");\"#;\n"},
	})
}

func TestWagonArguments(t *testing.T) {
	marked := func(name, args string, d []decl, f ...diag.Diagnostic) row {
		return row{name: name, src: use + "#[wagon" + args + "]\npub trait T {}\n", decls: d, finds: f}
	}
	t2 := pos(2, 1)
	retired := func(a string) diag.Diagnostic { return source.Retired(t2, a) }
	rows := []row{
		marked("empty parentheses", "()", []decl{declares("T", nil, t2)}),
		marked("name", `(name = "N")`, []decl{declares("N", nil, t2)}),
		marked("an empty name is stated", `(name = "", description = "a.interface.json")`, []decl{{role: source.Declares, desc: str("a.interface.json"), markers: []source.Position{t2}, stated: true}}),
		marked("a trailing comma", `(name = "N",)`, []decl{declares("N", nil, t2)}),
		marked("description and name", `(description = "a.interface.json", name = "N")`, []decl{declares("N", str("a.interface.json"), t2)}),
		marked("a raw description with hashes", `(description = r#"a.interface.json"#)`, []decl{declares("T", str("a.interface.json"), t2)}),
		marked("a decoded escape", `(name = "\u{41}b\x63")`, []decl{declares("Abc", nil, t2)}),
		marked("a line continuation", "(name = \"N\\\n    x\")", []decl{declares("Nx", nil, t2)}),
		marked("a byte string is not a literal", `(description = b"a.interface.json")`, nil, source.NotLiteral(t2, "description")),
		marked("a C string is not a literal", `(description = c"a.interface.json")`, nil, source.NotLiteral(t2, "description")),
		marked("a raw byte string is not a literal", `(description = br"a.interface.json")`, nil, source.NotLiteral(t2, "description")),
		marked("a suffixed string is not a literal", `(description = "a.interface.json"x)`, nil, source.NotLiteral(t2, "description")),
		marked("a parenthesized string is not a literal", `(description = ("a.interface.json"))`, nil, source.NotLiteral(t2, "description")),
		marked("a macro call is not a literal", `(description = concat!("a", ".interface.json"))`, nil, source.NotLiteral(t2, "description")),
		marked("two adjacent strings are not a literal", `(name = "A" "B")`, nil, source.NotLiteral(t2, "name")),
		marked("a number is not a literal", `(name = 5)`, nil, source.NotLiteral(t2, "name")),
		marked("a fraction is not a literal", `(description = 1.5)`, nil, source.NotLiteral(t2, "description")),
		marked("a character is not a literal", `(name = 'x')`, nil, source.NotLiteral(t2, "name")),
		marked("a byte is not a literal", `(name = b'x')`, nil, source.NotLiteral(t2, "name")),
		marked("a constant is not a literal", `(name = NAME)`, nil, source.NotLiteral(t2, "name")),
		marked("an unknown escape", `(name = "a\q")`, nil, source.BadEscape(t2, "name")),
		marked("a hex escape past 0x7f", `(name = "\x80")`, nil, source.BadEscape(t2, "name")),
		marked("a unicode escape with no closing brace", `(description = "\u{41.interface.json")`, nil, source.BadEscape(t2, "description")),
		marked("a raw string that is not UTF-8", "(name = r\"\xff\")", nil, source.NotLiteral(t2, "name")),
		marked("name with no value", `(name)`, nil, source.BadForm(t2)),
		marked("name with an empty value", `(name =)`, nil, source.BadForm(t2)),
		marked("name in parentheses", `(name("N"))`, nil, source.BadForm(t2)),
		marked("name without =", `(name "N")`, nil, source.BadForm(t2)),
		marked("a positional literal", `("N")`, nil, source.BadForm(t2)),
		marked("a lone comma", `(,)`, nil, source.BadForm(t2)),
		marked("two commas", `(name = "N",,)`, nil, source.BadForm(t2)),
		marked("name twice", `(name = "A", name = "A")`, nil, source.Repeated(t2, "name")),
		marked("description twice", `(description = "a.interface.json", description = X)`, nil, source.Repeated(t2, "description")),
		marked("an unknown argument", `(version = "1.0.0")`, nil, source.UnknownArgument(t2, "version")),
		marked("caller written by hand is unknown", `(caller)`, nil, source.UnknownArgument(t2, "caller")),
		marked("the generator's own argument written by hand is unknown", `(__caravan_generated_caller)`, nil, source.UnknownArgument(t2, "__caravan_generated_caller")),
		marked("a raw argument name is unknown", `(r#name = "N")`, nil, source.UnknownArgument(t2, "r#name")),
		marked("an attribute value", ` = "x"`, nil, source.BadForm(t2)),
		marked("brackets", `["x"]`, nil, source.BadForm(t2)),
		marked("braces", `{}`, nil, source.BadForm(t2)),
		marked("tokens after the arguments", `(name = "N") x`, nil, source.BadForm(t2)),
		marked("malformed before not-literal, though later in the text", `(name = X, version = "1")`, nil, source.UnknownArgument(t2, "version")),
		marked("of two malformed arguments the first in the text", `(version = "1", local)`, nil, source.UnknownArgument(t2, "version")),
		marked("of two not-literal arguments the first in the text", `(name = X, description = Y)`, nil, source.NotLiteral(t2, "name")),
		marked("local, bare", `(local)`, nil, retired("local")),
		marked("identity, bare", `(identity)`, nil, retired("identity")),
		marked("local with a value", `(local = true)`, nil, retired("local")),
		marked("identity with a value", `(identity = "x")`, nil, retired("identity")),
		marked("local with parentheses", `(local(x))`, nil, retired("local")),
		marked("identity with parentheses", `(identity())`, nil, retired("identity")),
		marked("local beside a good argument", `(name = "N", local)`, nil, retired("local")),
		{name: "local inside cfg_attr",
			src:   use + "#[cfg_attr(test, wagon(local))]\npub trait T {}\n",
			finds: []diag.Diagnostic{retired("local")}},
		{name: "identity inside nested cfg_attr",
			src:   use + "#[cfg_attr(a, cfg_attr(b, caravan_rpc::wagon(identity = false)))]\npub trait T {}\n",
			finds: []diag.Diagnostic{retired("identity")}},
	}
	check(t, rows)
}

func TestIncludeInterface(t *testing.T) {
	call := func(name, args string, d []decl, f ...diag.Diagnostic) row {
		return row{name: name, src: "caravan_rpc::include_interface!" + args + ";\n", decls: d, finds: f}
	}
	t1 := pos(1, 1)
	a := str("a.interface.json")
	check(t, []row{
		call("one argument", `("a.interface.json")`, []decl{declares("", a, t1)}),
		call("a trailing comma", `("a.interface.json",)`, []decl{declares("", a, t1)}),
		call("brackets", `["a.interface.json"]`, []decl{declares("", a, t1)}),
		call("braces", `{ "a.interface.json" }`, []decl{declares("", a, t1)}),
		call("a raw literal", `(r#"a.interface.json"#)`, []decl{declares("", a, t1)}),
		call("caller", `("a.interface.json", caller)`, []decl{calls("a.interface.json", t1)}),
		call("caller with a trailing comma", `("a.interface.json", caller,)`, []decl{calls("a.interface.json", t1)}),
		call("no argument", `()`, nil, source.BadForm(t1)),
		call("a lone comma", `(,)`, nil, source.BadForm(t1)),
		call("a second argument other than caller", `("a.interface.json", provider)`, nil, source.BadForm(t1)),
		call("a raw caller", `("a.interface.json", r#caller)`, nil, source.BadForm(t1)),
		call("a third argument", `("a.interface.json", caller, caller)`, nil, source.BadForm(t1)),
		call("an empty argument between", `("a.interface.json",, caller)`, nil, source.BadForm(t1)),
		call("a second string", `("a.interface.json", "b.interface.json")`, nil, source.BadForm(t1)),
		call("malformed before not-literal", `(PATH, provider)`, nil, source.BadForm(t1)),
		call("a number is not a literal", `(5)`, nil, source.NotLiteral(t1, "description")),
		call("a name is not a literal", `(PATH)`, nil, source.NotLiteral(t1, "description")),
		call("a byte string is not a literal", `(b"a.interface.json")`, nil, source.NotLiteral(t1, "description")),
		call("two strings are not a literal", `("a" ".interface.json")`, nil, source.NotLiteral(t1, "description")),
		call("an escape that cannot be read", `("a\q.interface.json", caller)`, nil, source.BadEscape(t1, "description")),
		{name: "the bare spelling, as a caller, stands at the macro path",
			src:   "mod m {\n    use caravan_rpc::include_interface;\n    include_interface!(\"a.interface.json\", caller);\n}\n",
			decls: []decl{calls("a.interface.json", pos(3, 5))}},
		{name: "the absolute spelling stands at its leading colons",
			src:   "  ::caravan_rpc::include_interface!(\"a.interface.json\");\n",
			decls: []decl{declares("", a, pos(1, 3))}},
	})
}

func TestStackedMarkers(t *testing.T) {
	check(t, []row{
		{name: "two markers stating the same facts are one declaration with two registrations",
			src:   use + "#[wagon]\n#[caravan_rpc::wagon]\npub trait Same {}\n",
			decls: []decl{declares("Same", nil, pos(2, 1), pos(3, 1))}},
		{name: "a name equal to the identifier states the same name",
			src:   use + "#[wagon]\n#[wagon(name = \"Same\")]\npub trait Same {}\n",
			decls: []decl{declares("Same", nil, pos(2, 1), pos(3, 1))}},
		{name: "a plain and a raw literal of one description agree",
			src:   use + "#[wagon(description = \"a.interface.json\")]\n#[wagon(description = r\"a.interface.json\")]\npub trait T {}\n",
			decls: []decl{declares("T", str("a.interface.json"), pos(2, 1), pos(3, 1))}},
		{name: "two markers in one cfg_attr are two registrations at one position",
			src:   use + "#[cfg_attr(x, wagon, wagon)]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(2, 1), pos(2, 1))}},
		{name: "a different name is a conflict at the first marker",
			src:   use + "#[wagon]\n#[wagon(name = \"Other\")]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.Conflict(pos(2, 1), "T")}},
		{name: "a different description is a conflict",
			src:   use + "#[wagon(description = \"a.interface.json\")]\n#[wagon]\npub trait r#T {}\n",
			finds: []diag.Diagnostic{source.Conflict(pos(2, 1), "T")}},
		{name: "a conflict through nested cfg_attr whatever the predicates",
			src:   use + "#[cfg_attr(all(), cfg_attr(all(), wagon(name = \"Renamed\")))]\n#[cfg_attr(any(), wagon)]\npub trait Nested {}\n",
			finds: []diag.Diagnostic{source.Conflict(pos(2, 1), "Nested")}},
		{name: "a fault on the second marker is the declaration's one finding, at that marker",
			src:   use + "#[wagon]\n#[wagon(local)]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.Retired(pos(3, 1), "local")}},
		{name: "malformed on a later marker comes before not-literal on an earlier one",
			src:   use + "#[wagon(name = X)]\n#[wagon(version = \"1\")]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.UnknownArgument(pos(3, 1), "version")}},
		{name: "of two not-literal markers the first",
			src:   use + "#[wagon(name = X)]\n#[wagon(description = Y)]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.NotLiteral(pos(2, 1), "name")}},
		{name: "a fault comes before a conflict",
			src:   use + "#[wagon(name = \"A\")]\n#[wagon(name = \"B\")]\n#[wagon(description = b\"x\")]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.NotLiteral(pos(4, 1), "description")}},
	})
}

func TestCfgAttr(t *testing.T) {
	check(t, []row{
		{name: "a marker in cfg_attr stands at the whole attribute",
			src:   use + "  #[cfg_attr(feature = \"rpc\", wagon)]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(2, 3))}},
		{name: "beside other attributes, with arguments and a trailing comma",
			src:   use + "#[cfg_attr(unix, allow(dead_code), caravan_rpc::wagon(name = \"N\"),)]\npub trait T {}\n",
			decls: []decl{declares("N", nil, pos(2, 1))}},
		{name: "nested three deep",
			src:   "#[cfg_attr(a, cfg_attr(b, cfg_attr(c, ::caravan_rpc::wagon)))]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(1, 1))}},
		{name: "cfg_attr with no attribute, a marker as the predicate, or inside another attribute is nothing",
			src: use + "#[cfg_attr(x)]\n#[cfg_attr(wagon)]\n#[cfg_attr(x, allow(wagon))]\n#[doc = \"#[wagon]\"]\npub trait T {}\n"},
		{name: "a malformed marker in cfg_attr",
			src:   use + "#[cfg_attr(test, wagon(color))]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.UnknownArgument(pos(2, 1), "color")}},
		{name: "a marker in cfg_attr on a struct is not on a trait",
			src:   use + "#[cfg_attr(test, wagon)]\npub struct S;\n",
			finds: []diag.Diagnostic{source.NotOnTrait(pos(2, 1))}},
	})
}
