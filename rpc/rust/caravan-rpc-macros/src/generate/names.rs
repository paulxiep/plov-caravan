//! The Rust spelling of each name a description gives, and of the items
//! `include_interface!` and `#[wagon]` add beside them.
//!
//! Every spelling is a legal Rust identifier, and every spelling that differs
//! from its wire name carries the wire name in an attribute, so the wire name
//! is always recovered from the code. Within one scope no two wire names get
//! one spelling, and no spelling is another item's:
//!
//! | Scope | Wire names | Spelling |
//! |---|---|---|
//! | the interface's methods, one method's parameters, one struct's fields | `^[a-z][a-z0-9_]*$` | the wire name; a Rust keyword as a raw identifier (`r#type`); `self`, `super`, `crate` with `_` appended until the spelling is no wire name of the scope and no other spelling (`self_`, or `self__` beside a wire name `self_`) |
//! | the items `include_interface!` puts in the author's module | the interface, the `$defs` entries | the wire name, with `_` appended for `Self` and for a name of Rust's prelude or a container the SDK's macros read by name (`Option_`, `HashMap_`), and then until it is taken by no item before it: the trait, `<Trait>HttpClient`, each `<Trait><Method>Call`, the named types in sorted order, then the error enums |
//! | the error enum of a method that lists errors | | `<Method>Error`, the method's wire name in PascalCase, with `_` appended until it is free |
//! | one error enum's variants | the errors the method lists, and the catch-all | the error name (`Self_` for `Self`); the catch-all `Other`, or `Other_` when the file declares an error named `Other` |
//! | one enum's variants | its wire values, any strings | each run of ASCII letters and digits with its first letter upper-cased, joined; `V` in front of one that would not start with a letter; then `_` appended, in the values' sorted order, until it is not `Self` and not taken |
//!
//! Names that come from a description never contain `_` where an appended
//! one stands: a type or error name has no `_` at all, an enum variant is
//! made of letters and digits, and a member name with `_` appended is checked
//! against every wire name of its scope.

use std::collections::BTreeSet;

use proc_macro2::{Ident, Span};

use crate::expand::{call_builder_name, to_pascal_case};

/// Keywords, in every edition, strict, reserved and weak: a member with one of
/// these names is spelled as a raw identifier.
pub(crate) const RAW_KEYWORDS: [&str; 54] = [
    "abstract",
    "as",
    "async",
    "auto",
    "await",
    "become",
    "box",
    "break",
    "const",
    "continue",
    "default",
    "do",
    "dyn",
    "else",
    "enum",
    "extern",
    "false",
    "final",
    "fn",
    "for",
    "gen",
    "if",
    "impl",
    "in",
    "let",
    "loop",
    "macro",
    "macro_rules",
    "match",
    "mod",
    "move",
    "mut",
    "override",
    "priv",
    "pub",
    "raw",
    "ref",
    "return",
    "safe",
    "static",
    "struct",
    "trait",
    "true",
    "try",
    "type",
    "typeof",
    "union",
    "unsafe",
    "unsized",
    "use",
    "virtual",
    "where",
    "while",
    "yield",
];

/// The member names Rust cannot spell, not even as raw identifiers.
pub(crate) const UNSPELLABLE_MEMBERS: [&str; 3] = ["self", "super", "crate"];

/// Type names `include_interface!` does not give an item in the author's
/// module: `Self`, which Rust cannot spell; the type and trait names of Rust's
/// prelude, which the item would hide from the rest of the module and from
/// code other macros generate there; and the map containers the SDK's macros
/// recognize in a signature by name.
pub(crate) const RESERVED_TYPES: [&str; 46] = [
    "Self",
    // The prelude, every edition.
    "AsMut",
    "AsRef",
    "AsyncFn",
    "AsyncFnMut",
    "AsyncFnOnce",
    "Box",
    "Clone",
    "Copy",
    "Default",
    "DoubleEndedIterator",
    "Drop",
    "Eq",
    "Err",
    "ExactSizeIterator",
    "Extend",
    "Fn",
    "FnMut",
    "FnOnce",
    "From",
    "FromIterator",
    "Future",
    "Into",
    "IntoFuture",
    "IntoIterator",
    "Iterator",
    "None",
    "Ok",
    "Option",
    "Ord",
    "PartialEq",
    "PartialOrd",
    "Result",
    "Send",
    "Sized",
    "Some",
    "String",
    "Sync",
    "ToOwned",
    "ToString",
    "TryFrom",
    "TryInto",
    "Unpin",
    "Vec",
    // Read by name as map containers.
    "BTreeMap",
    "HashMap",
];

/// One spelling: the identifier's text without `r#`, and whether it is
/// written raw.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Spelling {
    /// The text, without `r#`.
    pub(crate) text: String,
    /// Whether the identifier is written `r#text`.
    pub(crate) raw: bool,
}

impl Spelling {
    fn plain(text: String) -> Self {
        Spelling { text, raw: false }
    }

    /// The identifier, at `span`.
    pub(crate) fn ident(&self, span: Span) -> Ident {
        if self.raw {
            Ident::new_raw(&self.text, span)
        } else {
            Ident::new(&self.text, span)
        }
    }

    /// The identifier as Rust source text.
    #[cfg(test)]
    pub(crate) fn source(&self) -> String {
        if self.raw {
            format!("r#{}", self.text)
        } else {
            self.text.clone()
        }
    }
}

/// The spellings of the member names of one scope (the interface's methods,
/// one method's parameters, one struct's fields), in the order given. The
/// wire names of a scope are distinct.
pub(crate) fn members(wires: &[&str]) -> Vec<Spelling> {
    let mut taken: BTreeSet<String> = wires.iter().map(|w| (*w).to_string()).collect();
    wires
        .iter()
        .map(|wire| {
            if UNSPELLABLE_MEMBERS.contains(wire) {
                let mut text = format!("{wire}_");
                while taken.contains(&text) {
                    text.push('_');
                }
                taken.insert(text.clone());
                Spelling::plain(text)
            } else {
                Spelling {
                    text: (*wire).to_string(),
                    raw: RAW_KEYWORDS.contains(wire),
                }
            }
        })
        .collect()
}

/// The items in the author's module, by their Rust names.
#[derive(Debug)]
pub(crate) struct Items {
    /// The trait.
    pub(crate) interface: String,
    /// Each `$defs` entry's name, in the order given.
    pub(crate) types: Vec<String>,
    /// Each error enum's name, in the order given.
    pub(crate) error_enums: Vec<String>,
}

/// The names of the items in the author's module. `methods` are the Rust
/// names of the trait's methods, without `r#`; `types` the `$defs` names;
/// `listing` the wire names of the methods that list errors.
pub(crate) fn items(interface: &str, methods: &[&str], types: &[&str], listing: &[&str]) -> Items {
    let mut taken: BTreeSet<String> = BTreeSet::new();
    let mut interface_name = interface.to_string();
    if RESERVED_TYPES.contains(&interface) {
        interface_name.push('_');
    }
    taken.insert(interface_name.clone());
    // What `#[wagon]` adds beside the trait.
    taken.insert(format!("{interface_name}HttpClient"));
    for m in methods {
        taken.insert(call_builder_name(&interface_name, m));
    }
    let mut claim = |mut text: String| {
        while taken.contains(&text) {
            text.push('_');
        }
        taken.insert(text.clone());
        text
    };
    let types = types
        .iter()
        .map(|t| {
            let mut text = (*t).to_string();
            if RESERVED_TYPES.contains(t) {
                text.push('_');
            }
            claim(text)
        })
        .collect();
    let error_enums = listing
        .iter()
        .map(|m| claim(format!("{}Error", to_pascal_case(m))))
        .collect();
    Items {
        interface: interface_name,
        types,
        error_enums,
    }
}

/// The variant of a declared error: its name, or `Self_` for `Self`.
pub(crate) fn error_variant(name: &str) -> String {
    if name == "Self" {
        "Self_".to_string()
    } else {
        name.to_string()
    }
}

/// The catch-all variant of every error enum of a file: `Other`, or `Other_`
/// when the file declares an error named `Other`.
pub(crate) fn catch_all(declared: &[&str]) -> String {
    if declared.contains(&"Other") {
        "Other_".to_string()
    } else {
        "Other".to_string()
    }
}

/// The variants of an enum with the wire values `values`, given sorted.
pub(crate) fn enum_variants(values: &[&str]) -> Vec<String> {
    let mut taken: BTreeSet<String> = BTreeSet::new();
    taken.insert("Self".to_string());
    values
        .iter()
        .map(|value| {
            let mut text = String::new();
            for part in value.split(|c: char| !c.is_ascii_alphanumeric()) {
                let mut chars = part.chars();
                if let Some(first) = chars.next() {
                    text.push(first.to_ascii_uppercase());
                    text.push_str(chars.as_str());
                }
            }
            if !text.starts_with(|c: char| c.is_ascii_alphabetic()) {
                text.insert(0, 'V');
            }
            while taken.contains(&text) {
                text.push('_');
            }
            taken.insert(text.clone());
            text
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Whether `source` is an identifier Rust accepts where a name goes.
    fn legal(source: &str) -> bool {
        syn::parse_str::<syn::Ident>(source).is_ok()
    }

    /// The wire name the code states for `spelling`: the attribute's, when the
    /// spelling differs from the wire name, else the spelling without `r#`.
    fn read_back(spelling: &Spelling, wire: &str) -> String {
        let attribute = (spelling.text != wire).then(|| wire.to_string());
        attribute.unwrap_or_else(|| spelling.text.clone())
    }

    /// Member names: every keyword, every keyword with one and two `_`
    /// appended, the names Rust cannot spell with up to three `_` appended,
    /// and every name of up to three characters over `a`, `s`, `_` and `1`.
    fn member_universe() -> Vec<String> {
        let mut all: BTreeSet<String> = BTreeSet::new();
        for k in RAW_KEYWORDS.iter().chain(UNSPELLABLE_MEMBERS.iter()) {
            all.insert((*k).to_string());
            all.insert(format!("{k}_"));
            all.insert(format!("{k}__"));
            all.insert(format!("{k}___"));
        }
        let rest = ['a', 's', '_', '1'];
        for first in ['a', 's'] {
            all.insert(first.to_string());
            for b in rest {
                all.insert(format!("{first}{b}"));
                for c in rest {
                    all.insert(format!("{first}{b}{c}"));
                }
            }
        }
        all.into_iter().collect()
    }

    fn assert_injective(spellings: &[String], what: &str) {
        let distinct: BTreeSet<&String> = spellings.iter().collect();
        assert_eq!(
            distinct.len(),
            spellings.len(),
            "{what}: two names share a spelling"
        );
    }

    #[test]
    fn members_are_legal_distinct_and_read_back() {
        let universe = member_universe();
        // One scope holding every name: stronger than any real scope, whose
        // names also differ in their camelCase forms.
        let wires: Vec<&str> = universe.iter().map(String::as_str).collect();
        let spelled = members(&wires);
        let texts: Vec<String> = spelled.iter().map(|s| s.text.clone()).collect();
        assert_injective(&texts, "one scope of every member name");
        for (wire, s) in wires.iter().zip(&spelled) {
            assert!(
                legal(&s.source()),
                "{wire}: `{}` is not an identifier",
                s.source()
            );
            assert_eq!(read_back(s, wire), *wire);
            if !UNSPELLABLE_MEMBERS.contains(wire) {
                assert_eq!(s.text, *wire, "{wire} is respelled");
            }
        }
        // Every scope of one or two names drawn from the universe.
        for (i, a) in wires.iter().enumerate() {
            for b in &wires[i + 1..] {
                let pair = members(&[a, b]);
                assert_ne!(pair[0].text, pair[1].text, "{a} and {b}");
                assert_eq!(read_back(&pair[0], a), *a);
                assert_eq!(read_back(&pair[1], b), *b);
            }
        }
        assert_eq!(members(&["self", "self_"])[0].text, "self__");
        assert_eq!(members(&["self"])[0].text, "self_");
        assert_eq!(members(&["type"])[0].source(), "r#type");
    }

    #[test]
    fn enum_variants_are_legal_and_distinct() {
        // Every value of up to three characters over an alphabet with the
        // empty separator cases, case pairs, digits, non-ASCII and `Self`.
        let alphabet = ["a", "A", "_", "-", "1", "\u{e9}", " ", "Self", "self", "V"];
        let mut values: BTreeSet<String> = BTreeSet::new();
        values.insert(String::new());
        for a in alphabet {
            values.insert(a.to_string());
            for b in alphabet {
                values.insert(format!("{a}{b}"));
                for c in alphabet {
                    values.insert(format!("{a}{b}{c}"));
                }
            }
        }
        // The format sorts by UTF-16 code units; any fixed order will do here.
        let list: Vec<&str> = values.iter().map(String::as_str).collect();
        let variants = enum_variants(&list);
        assert_injective(&variants, "one enum of every value");
        for (value, v) in list.iter().zip(&variants) {
            assert!(legal(v), "{value:?}: `{v}` is not an identifier");
            assert_ne!(v, "Self");
        }
        assert_eq!(enum_variants(&["fast", "safe"]), ["Fast", "Safe"]);
        assert_eq!(enum_variants(&["aB", "a_b"]), ["AB", "AB_"]);
        assert_eq!(enum_variants(&["", "1", "Self"]), ["V", "V1", "Self_"]);
    }

    #[test]
    fn items_are_legal_and_distinct() {
        // Type names that meet every item the module holds: the reserved
        // names, the interface's own name, the names `#[wagon]` adds and the
        // error enums' names, each with `_` appended as a later rename would.
        let interface = "Api";
        let methods = ["a", "self_", "type", "charge"];
        let mut types: BTreeSet<String> = BTreeSet::new();
        for r in RESERVED_TYPES {
            types.insert(r.to_string());
        }
        for t in [
            "Api",
            "ApiHttpClient",
            "ApiACall",
            "ApiSelfCall",
            "ApiTypeCall",
            "ApiChargeCall",
            "ChargeError",
            "AError",
            "SelfError",
            "Other",
        ] {
            types.insert(t.to_string());
        }
        let types: Vec<&str> = types
            .iter()
            .map(String::as_str)
            .filter(|t| !t.contains('_'))
            .collect();
        let listing = ["a", "charge", "self"];
        let got = items(interface, &methods, &types, &listing);
        let mut all = vec![
            got.interface.clone(),
            format!("{}HttpClient", got.interface),
        ];
        all.extend(methods.iter().map(|m| call_builder_name(&got.interface, m)));
        all.extend(got.types.iter().cloned());
        all.extend(got.error_enums.iter().cloned());
        assert_injective(&all, "the items of one module");
        for name in &all {
            assert!(legal(name), "`{name}` is not an identifier");
            assert!(
                !RESERVED_TYPES.contains(&name.as_str()),
                "`{name}` is reserved"
            );
        }
        assert_eq!(got.interface, "Api");
        assert_eq!(items("Self", &[], &[], &[]).interface, "Self_");
        assert_eq!(items("Option", &[], &[], &[]).interface, "Option_");
        let t = items(
            "Api",
            &["charge"],
            &["ApiChargeCall", "ChargeError", "Api"],
            &["charge"],
        );
        assert_eq!(t.types, ["ApiChargeCall_", "ChargeError", "Api_"]);
        assert_eq!(t.error_enums, ["ChargeError_"]);
    }

    #[test]
    fn every_interface_name_keeps_its_items_apart() {
        // For every reserved name and a plain one as the interface, the items
        // stay distinct even when the types are named after them.
        for interface in RESERVED_TYPES.iter().copied().chain(["Api"]) {
            let got_trait = items(interface, &[], &[], &[]).interface;
            let types = [interface, "Self", "Option"];
            let got = items(interface, &["self_"], &types, &["self"]);
            let mut all = vec![
                got.interface.clone(),
                format!("{got_trait}HttpClient"),
                format!("{got_trait}SelfCall"),
            ];
            all.extend(got.types);
            all.extend(got.error_enums);
            assert_injective(&all, interface);
            for name in &all {
                assert!(legal(name), "{interface}: `{name}`");
            }
        }
    }

    #[test]
    fn error_variants() {
        assert_eq!(error_variant("Self"), "Self_");
        assert_eq!(error_variant("CardDeclined"), "CardDeclined");
        assert_eq!(catch_all(&["CardDeclined"]), "Other");
        assert_eq!(catch_all(&["Other", "Self"]), "Other_");
        assert!(legal("Self_") && legal("Other_"));
    }

    #[test]
    fn call_builder_names() {
        assert_eq!(
            call_builder_name("Api", "echo_optional"),
            "ApiEchoOptionalCall"
        );
        assert_eq!(to_pascal_case("self_"), "Self");
        assert_eq!(to_pascal_case("a__b"), "AB");
        assert_eq!(to_pascal_case("item_2"), "Item2");
    }
}
