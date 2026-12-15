package rust

import (
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

const trait = "#[wagon]\npub trait T {}\n"

// boundRow is a file whose first line binds wagon as given, then a marked trait
// at line 2.
func boundRow(name, binding string) row {
	return row{name: name, src: binding + "\n" + trait, decls: []decl{declares("T", nil, pos(2, 1))}}
}

// unboundRow is a file whose first line binds as given, then a marked trait at
// line 2, and the warning for root at the given position.
func unboundRow(name, binding, root string, warn source.Position) row {
	return row{name: name, src: binding + "\n" + trait, finds: []diag.Diagnostic{source.NotBound(warn, root)}}
}

func TestBindings(t *testing.T) {
	check(t, []row{
		boundRow("use caravan_rpc::wagon", "use caravan_rpc::wagon;"),
		boundRow("use ::caravan_rpc::wagon", "use ::caravan_rpc::wagon;"),
		boundRow("pub use, in a group", "pub use caravan_rpc::{RpcError, wagon};"),
		boundRow("a group with self", "use caravan_rpc::{self, wagon};"),
		boundRow("groups nested", "use caravan_rpc::{{{wagon}}};"),
		boundRow("a group with no prefix", "use {caravan_rpc::wagon, std::fmt};"),
		boundRow("a group under a leading ::", "use ::caravan_rpc::{wagon};"),
		boundRow("the glob", "use caravan_rpc::*;"),
		boundRow("the absolute glob", "use ::caravan_rpc::*;"),
		boundRow("a raw identifier", "use r#caravan_rpc::r#wagon;"),
		boundRow("a rename to its own name", "use caravan_rpc::wagon as wagon;"),
		boundRow("self in a nested group", "use caravan_rpc::wagon::{self};"),
		boundRow("an explicit import beside another glob", "use caravan_rpc::wagon; use other::*;"),
		boundRow("the crate itself imported", "use caravan_rpc; use caravan_rpc::wagon;"),
		boundRow("extern crate of the crate itself", "extern crate caravan_rpc; use caravan_rpc::wagon;"),
		{name: "the binding after the marker",
			src:   trait + "use caravan_rpc::wagon;\n",
			decls: []decl{declares("T", nil, pos(1, 1))}},
		unboundRow("nothing binds it: at the use", "", wagonName, pos(2, 1)),
		unboundRow("another crate's wagon", "use trains::wagon;", wagonName, pos(1, 1)),
		unboundRow("the crate's own path", "use crate::wagon;", wagonName, pos(1, 1)),
		unboundRow("another item renamed to wagon", "use caravan_rpc::RpcError as wagon;", wagonName, pos(1, 1)),
		unboundRow("the first binding that prevents it", "use caravan_rpc::wagon; use a::wagon; use b::wagon;", wagonName, pos(1, 25)),
		boundRow("another glob beside the SDK's glob", "use caravan_rpc::*; use other::*;"),
		unboundRow("another glob alone: at the use", "use other::*;", wagonName, pos(2, 1)),
		unboundRow("a module named caravan_rpc beside the import", "use caravan_rpc::wagon; mod caravan_rpc;", crateName, pos(1, 25)),
		unboundRow("a module named caravan_rpc beside the glob", "use caravan_rpc::*; mod caravan_rpc {}", crateName, pos(1, 21)),
		unboundRow("an inline unsafe module with attributes", "use caravan_rpc::wagon; #[path = \"x\"] pub unsafe mod caravan_rpc {}", crateName, pos(1, 39)),
		unboundRow("a use binding caravan_rpc", "use caravan_rpc::wagon; use trains as caravan_rpc;", crateName, pos(1, 25)),
		unboundRow("a use of another path ending in caravan_rpc", "use caravan_rpc::wagon; use crate::caravan_rpc;", crateName, pos(1, 25)),
		unboundRow("extern crate as caravan_rpc", "use caravan_rpc::wagon; extern crate trains as caravan_rpc;", crateName, pos(1, 25)),
		boundRow("the absolute import beside a module named caravan_rpc", "use ::caravan_rpc::wagon; mod caravan_rpc {}"),
		boundRow("the absolute glob beside a module named caravan_rpc", "use ::caravan_rpc::*; mod caravan_rpc {}"),
		{name: "the qualified spelling needs no import",
			src:   "#[caravan_rpc::wagon]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(1, 1))}},
		{name: "the qualified spelling beside a module named caravan_rpc",
			src:   "mod caravan_rpc {}\n#[caravan_rpc::wagon]\npub trait T {}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(1, 1), crateName)}},
		{name: "the absolute spelling beside a module named caravan_rpc",
			src:   "mod caravan_rpc {}\n#[::caravan_rpc::wagon]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(2, 1))}},
		{name: "a file macro named include_interface prevents the bare spelling, wherever it is",
			src:   "use caravan_rpc::include_interface;\ninclude_interface!(\"a.interface.json\");\nfn f() {\n    macro_rules! include_interface { () => {} }\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(4, 5), includeName)}},
		{name: "a file macro named include_interface leaves the qualified spelling",
			src:   "macro_rules! include_interface { () => {} }\ncaravan_rpc::include_interface!(\"a.interface.json\");\n",
			decls: []decl{declares("", str("a.interface.json"), pos(2, 1))}},
		{name: "a use of the marker that is never used gives nothing",
			src: "use caravan_rpc::wagon;\nuse trains::wagon;\nmod caravan_rpc {}\n"},
	})
}

func TestSpellings(t *testing.T) {
	check(t, []row{
		{name: "another package's markers are silent",
			src: "#[trains::wagon]\npub trait A {}\ntrains::include_interface!(\"a.interface.json\");\n#[caravan_rpc_macros::wagon]\npub trait B {}\n#[caravan_rpc::macros::wagon]\npub trait C {}\n#[::wagon]\npub trait D {}\n"},
		{name: "other attributes and macros of the SDK are not markers",
			src: "#[caravan_rpc::include_interface]\npub trait A {}\ncaravan_rpc::wagon!(\"a\");\n#[derive(caravan_rpc::WireShape)]\nstruct S;\n"},
		{name: "a raw marker name is the marker",
			src:   "use caravan_rpc::wagon;\n#[r#wagon]\npub trait A {}\n",
			decls: []decl{declares("A", nil, pos(2, 1))}},
		{name: "self::wagon is not followed, even beside the import",
			src:   "use caravan_rpc::wagon;\n#[self::wagon]\npub trait A {}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(2, 1), wagonName)}},
		{name: "crate:: and super:: paths are not followed",
			src:   "#[crate::rpc::wagon]\npub trait A {}\nmod m {\n    super::include_interface!(\"a.interface.json\");\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(1, 1), wagonName), source.NotBound(pos(4, 5), includeName)}},
		{name: "a rename of the marker is warned at the import, used or not",
			src:   "use caravan_rpc::wagon as seam;\n#[seam]\npub trait A {}\n",
			finds: []diag.Diagnostic{source.MarkerRenamed(pos(1, 1), "seam")}},
		{name: "a rename of include_interface in a group",
			src:   "use caravan_rpc::{wagon, include_interface as generate};\n",
			finds: []diag.Diagnostic{source.MarkerRenamed(pos(1, 1), "generate")}},
		{name: "a rename of the crate",
			src:   "use caravan_rpc as rpc;\n#[rpc::wagon]\npub trait A {}\n",
			finds: []diag.Diagnostic{source.PackageRenamed(pos(1, 1), "rpc")}},
		{name: "a rename of the crate through self",
			src:   "pub use ::caravan_rpc::{self as c};\n",
			finds: []diag.Diagnostic{source.PackageRenamed(pos(1, 1), "c")}},
		{name: "a rename of the crate by extern crate",
			src:   "extern crate caravan_rpc as rpc;\n",
			finds: []diag.Diagnostic{source.PackageRenamed(pos(1, 1), "rpc")}},
		{name: "a rename inside a function is warned too",
			src:   "fn f() {\n    use caravan_rpc::wagon as seam;\n}\n",
			finds: []diag.Diagnostic{source.MarkerRenamed(pos(2, 5), "seam")}},
		{name: "an import as _ binds nothing",
			src: "use caravan_rpc::wagon as _;\nextern crate caravan_rpc as _;\n"},
	})
}

func TestModuleScoping(t *testing.T) {
	check(t, []row{
		{name: "a module's own import",
			src:   "pub(crate) mod a {\n    use caravan_rpc::wagon;\n    #[wagon]\n    pub trait A {}\n}\n",
			decls: []decl{declares("A", nil, pos(3, 5))}},
		{name: "a module does not inherit its parent's import",
			src:   "use caravan_rpc::wagon;\nmod a {\n    #[wagon]\n    pub trait A {}\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(3, 5), wagonName)}},
		{name: "a parent does not see a child's import",
			src:   "mod a {\n    use caravan_rpc::wagon;\n}\n#[wagon]\npub trait A {}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(4, 1), wagonName)}},
		{name: "a child's module named caravan_rpc does not prevent the parent's",
			src:   "use caravan_rpc::wagon;\nmod a {\n    mod caravan_rpc {}\n}\n#[wagon]\npub trait A {}\n",
			decls: []decl{declares("A", nil, pos(5, 1))}},
		{name: "a use inside a function binds nothing for the module",
			src:   "fn f() {\n    use caravan_rpc::wagon;\n}\nmod m {\n    #[wagon]\n    pub trait A {}\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(5, 5), wagonName)}},
		{name: "two modules deep, each with its import",
			src:   "#[cfg(x)]\nmod a {\n    use caravan_rpc::wagon;\n    mod b {\n        use ::caravan_rpc::wagon;\n        #[wagon] pub trait B {}\n    }\n    #[wagon] pub trait A {}\n}\n",
			decls: []decl{declares("B", nil, pos(6, 9)), declares("A", nil, pos(8, 5))}},
		{name: "one warning per root name in a file, at the first use when nothing binds",
			src:   "mod a {\n    #[wagon] pub trait A {}\n}\nmod b {\n    #[wagon] pub trait B {}\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(2, 5), wagonName)}},
		{name: "one warning per root name, at a binding that prevents it before any bare use",
			src:   "mod a {\n    #[wagon] pub trait A {}\n}\nmod b {\n    use trains::wagon;\n    #[wagon] pub trait B {}\n}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(5, 5), wagonName)}},
		{name: "a binding in a module with no use of the name prevents nothing",
			src:   "mod a {\n    use trains::wagon;\n}\n#[wagon] pub trait B {}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(4, 1), wagonName)}},
		{name: "one module established, another not",
			src:   "mod a {\n    use caravan_rpc::wagon;\n    #[wagon] pub trait A {}\n}\nmod b {\n    #[wagon] pub trait B {}\n}\n",
			decls: []decl{declares("A", nil, pos(3, 5))},
			finds: []diag.Diagnostic{source.NotBound(pos(6, 5), wagonName)}},
		{name: "two root names give two warnings",
			src:   "mod caravan_rpc {}\n#[caravan_rpc::wagon] pub trait A {}\n#[wagon] pub trait B {}\n",
			finds: []diag.Diagnostic{source.NotBound(pos(1, 1), crateName), source.NotBound(pos(3, 1), wagonName)}},
		{name: "identity before position and arguments",
			src:   "use crate::wagon;\nfn f() {\n    #[wagon(local)] trait A {}\n}\n#[wagon(local)] pub trait B {}\n#[wagon] struct S;\n",
			finds: []diag.Diagnostic{source.NotBound(pos(1, 1), wagonName)}},
		{name: "a marker whose identity fails does not hide the SDK's marker beside it",
			src:   "#[caravan_rpc::wagon]\n#[wagon]\npub trait T {}\n",
			decls: []decl{declares("T", nil, pos(1, 1))},
			finds: []diag.Diagnostic{source.NotBound(pos(2, 1), wagonName)}},
	})
}
