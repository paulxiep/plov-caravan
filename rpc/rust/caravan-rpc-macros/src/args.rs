//! The arguments of `#[wagon(...)]`, the `#[wire(name = "…")]` attribute, and
//! the description format's name patterns.
//!
//! `#[wagon]` takes, in any order and each at most once:
//! - `description = "<path>"`: the interface description, a string literal
//!   resolved against the source file that holds the attribute (see
//!   [`crate::anchor`]);
//! - `name = "<Name>"`: the interface name on the wire, for a name the trait
//!   cannot have (`Self`).
//!
//! `include_interface!("…", caller)` adds one more, [`CALLER_KEY`], which
//! only that macro writes: the trait is a caller of an interface declared
//! elsewhere. It is not documented to authors, and `#[wagon(caller)]` written
//! by hand is refused.
//!
//! The retired `local` and `identity` are refused with the migration.
//!
//! `#[wire(name = "…")]` states a wire name Rust cannot spell. `#[wagon]`
//! takes it off a trait method or a method parameter; `#[derive(WireShape)]`
//! reads it on a struct or an enum, and `#[derive(WagonError)]` on a variant.

use proc_macro2::TokenStream as TokenStream2;
use syn::{Attribute, LitStr};

/// The parsed arguments of `#[wagon(...)]`.
#[derive(Default)]
pub(crate) struct WagonArgs {
    /// `description = "…"`, as written.
    pub(crate) description: Option<LitStr>,
    /// `name = "…"`, as written.
    pub(crate) name: Option<LitStr>,
    /// The trait is a generated caller ([`CALLER_KEY`]): it calls an
    /// interface declared elsewhere and can neither provide nor serve it.
    pub(crate) caller: bool,
}

/// The argument `include_interface!("…", caller)` passes to `#[wagon]`. Its
/// name is the macro's own: no author has a reason to write it.
pub(crate) const CALLER_KEY: &str = "__caravan_generated_caller";

const WAGON_FORMS: &str = "expected #[wagon] or #[wagon(description = \"<file>.interface.json\")], with an optional name = \"<Name>\"";

/// The migration of a retired argument (`local`, `identity`).
fn retired(argument: &str) -> String {
    format!(
        "#[wagon({argument})] is retired: every wagon can be called across processes. \
         For an interface that must stay in its process, remove #[wagon] and use an ordinary trait; \
         to keep it a wagon, give it a wire-compatible contract and write #[wagon]"
    )
}

/// Why `#[wagon(caller)]` is refused.
const CALLER_BY_HAND: &str = "#[wagon(caller)] is not an argument of #[wagon]: a trait written with #[wagon] declares its interface. \
     To call an interface declared elsewhere, generate its caller from the published description \
     with include_interface!(\"<file>.interface.json\", caller)";

/// Parse the tokens inside `#[wagon(...)]`.
pub(crate) fn parse_wagon_args(tokens: TokenStream2) -> syn::Result<WagonArgs> {
    let mut args = WagonArgs::default();
    if tokens.is_empty() {
        return Ok(args);
    }
    let parser = syn::meta::parser(|meta| {
        if meta.path.is_ident("local") || meta.path.is_ident("identity") {
            let argument = if meta.path.is_ident("local") { "local" } else { "identity" };
            Err(meta.error(retired(argument)))
        } else if meta.path.is_ident("caller") {
            Err(meta.error(CALLER_BY_HAND))
        } else if meta.path.is_ident(CALLER_KEY) {
            if args.caller {
                return Err(meta.error("duplicate #[wagon] argument"));
            }
            args.caller = true;
            Ok(())
        } else if meta.path.is_ident("description") {
            if args.description.is_some() {
                return Err(meta.error("duplicate #[wagon] argument `description`"));
            }
            args.description = Some(literal(&meta, "description")?);
            Ok(())
        } else if meta.path.is_ident("name") {
            if args.name.is_some() {
                return Err(meta.error("duplicate #[wagon] argument `name`"));
            }
            args.name = Some(literal(&meta, "name")?);
            Ok(())
        } else {
            Err(meta.error(format!("unsupported #[wagon] argument; {WAGON_FORMS}")))
        }
    });
    syn::parse::Parser::parse2(parser, tokens)?;
    Ok(args)
}

/// The string literal after `<key> =`.
fn literal(meta: &syn::meta::ParseNestedMeta<'_>, key: &str) -> syn::Result<LitStr> {
    let value = meta.value()?;
    let expr: syn::Expr = value.parse()?;
    match expr {
        syn::Expr::Lit(syn::ExprLit {
            lit: syn::Lit::Str(lit),
            ..
        }) => Ok(lit),
        other => Err(syn::Error::new_spanned(
            other,
            format!("#[wagon({key} = ...)] takes a string literal, written in the source"),
        )),
    }
}

/// Whether `attr` is `#[wire(...)]`.
pub(crate) fn is_wire_attr(attr: &Attribute) -> bool {
    attr.path().is_ident("wire")
}

/// The name in `#[wire(name = "…")]` among `attrs`, if there is one.
pub(crate) fn wire_name(attrs: &[Attribute]) -> syn::Result<Option<LitStr>> {
    let mut found: Option<LitStr> = None;
    for attr in attrs.iter().filter(|a| is_wire_attr(a)) {
        if found.is_some() {
            return Err(syn::Error::new_spanned(
                attr,
                "duplicate #[wire(...)] attribute",
            ));
        }
        let mut name: Option<LitStr> = None;
        attr.parse_nested_meta(|meta| {
            if meta.path.is_ident("name") && name.is_none() {
                let lit: LitStr = meta.value()?.parse()?;
                name = Some(lit);
                Ok(())
            } else {
                Err(meta.error("expected #[wire(name = \"...\")]"))
            }
        })?;
        match name {
            Some(lit) => found = Some(lit),
            None => {
                return Err(syn::Error::new_spanned(
                    attr,
                    "expected #[wire(name = \"...\")]",
                ));
            }
        }
    }
    Ok(found)
}

/// Remove `#[wire(...)]` from `attrs` and return its name.
pub(crate) fn take_wire_name(attrs: &mut Vec<Attribute>) -> syn::Result<Option<LitStr>> {
    let name = wire_name(attrs)?;
    attrs.retain(|a| !is_wire_attr(a));
    Ok(name)
}

/// A method, parameter or struct field name: `^[a-z][a-z0-9_]*$`.
pub(crate) fn is_member_name(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_lowercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_')
}

/// An interface, named type or declared error name: `^[A-Z][A-Za-z0-9]*$`.
pub(crate) fn is_type_name(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_uppercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_alphanumeric())
}
