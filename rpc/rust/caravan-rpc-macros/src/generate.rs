//! `include_interface!("<file>.interface.json")`: the code a caller or a
//! provider needs from a description someone else wrote, generated in the
//! module that holds the call.
//!
//! The path is resolved against the directory of the source file that holds
//! the call, as `#[wagon(description = "…")]` resolves its path. The macro
//! reads the file and expands to:
//!
//! - each `$defs` struct as a `pub struct` with `pub` fields in the file's
//!   (sorted) order, deriving `Debug`, `Clone`, `PartialEq`, Serde's
//!   `Serialize` and `Deserialize`, and `caravan_rpc::WireShape`. A required
//!   field of type `T` is `T`, a required field that may be null is
//!   `Option<T>`, and an omittable field is `Option<T>` with
//!   `#[serde(default, skip_serializing_if = "Option::is_none")]`: absent when
//!   `None`, which the format makes the same as `null`;
//! - each `$defs` enum as a `pub enum` of unit variants, each with its wire
//!   value in `#[serde(rename = "…")]`, deriving `Copy`, `Eq` and `Hash` as
//!   well;
//! - for each method that lists errors, a `pub enum <Method>Error` deriving
//!   `Debug`, `Clone`, `PartialEq` and `caravan_rpc::WagonError`: one variant
//!   per listed error, `{ message: String }` or
//!   `{ message: String, details: T }`, and the catch-all `Other(RpcError)`;
//! - the interface as a `pub trait` with
//!   `#[caravan_rpc::wagon(description = "<the same path>")]`, every method an
//!   `async fn` taking `&self`, the parameters in their declared order with
//!   the file's defaults, returning `Result<T, <Method>Error>`, or
//!   `Result<T, caravan_rpc::RpcError>` for a method that lists no errors.
//!   `#[wagon]` checks it against the file as it checks a hand-written trait
//!   and generates its client, call builders and server handler.
//!
//! The code declares the interface: it may provide and serve it, as a
//! hand-written `#[wagon]` trait may. `include_interface!("…", caller)`
//! generates the same items for code that only calls an interface declared
//! elsewhere: the trait's `#[wagon]` carries the macro's own argument
//! (`args::CALLER_KEY`), so it keeps the checks, the metadata with the
//! version, the client and the transport, and gets neither
//! `caravan_rpc::Servable` nor a server handler.
//!
//! The wire types are `bool`, `i64`, `f64`, `String`, `caravan_rpc::Bytes`,
//! `Vec<T>`, `BTreeMap<String, T>` and `Option<T>`. A struct field holding a
//! named struct that may be null is boxed, `Option<Box<T>>`, when that struct
//! holds the field's own struct again through fields that hold structs
//! directly (not in a list or a map): a value type cannot contain itself, and
//! the format makes every such cycle pass through a nullable reference, so
//! boxing those alone ends every cycle. Nothing else is boxed.
//!
//! [`names`] gives every Rust spelling. A description beyond what this SDK
//! binds is refused, naming the declaration: a path deeper than `#[wagon]`
//! allows ([`check::deep_paths`]), and a default that
//! `#[default(json = "…")]` cannot hold.

mod names;

use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::path::PathBuf;

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::quote;
use syn::LitStr;
use syn::parse::{Parse, ParseStream};

use crate::anchor::{self, Unresolved, quoted};
use crate::args;
use crate::check;
use crate::defaults::{self, DefaultForm};
use crate::description::model::{Description, Field, Kind, NamedForm};
use crate::description::{self, model, rule};

use names::Spelling;

/// The input: the path of the description, and whether the code only calls
/// the interface.
struct Input {
    lit: LitStr,
    caller: bool,
}

const USAGE: &str = "include_interface! takes a string literal, the path of an interface description relative to the source file that holds the call, and optionally `caller`: include_interface!(\"payments.interface.json\") declares the interface, include_interface!(\"payments.interface.json\", caller) only calls it";

impl Parse for Input {
    fn parse(input: ParseStream<'_>) -> syn::Result<Self> {
        let usage = |e: syn::Error| syn::Error::new(e.span(), USAGE);
        let lit: LitStr = input.parse().map_err(usage)?;
        let mut caller = false;
        if input.peek(syn::Token![,]) {
            let _: syn::Token![,] = input.parse()?;
            if !input.is_empty() {
                let word: syn::Ident = input.parse().map_err(usage)?;
                if word != "caller" {
                    return Err(syn::Error::new(word.span(), USAGE));
                }
                caller = true;
                if input.peek(syn::Token![,]) {
                    let _: syn::Token![,] = input.parse()?;
                }
            }
        }
        if !input.is_empty() {
            return Err(input.error(USAGE));
        }
        Ok(Input { lit, caller })
    }
}

/// Expand the generating macro's input.
pub(crate) fn expand(input: TokenStream2) -> syn::Result<TokenStream2> {
    if input.is_empty() {
        return Err(syn::Error::new(Span::call_site(), USAGE));
    }
    let Input { lit, caller } = syn::parse2(input)?;
    let desc = load(&lit)?;
    refuse_beyond(&lit, &desc)?;
    Ok(generated(&lit, &desc, caller))
}

/// The code generated from `desc`, a description `refuse_beyond` accepts,
/// read from the file `lit` names: a declaration of the interface, or with
/// `caller` a caller of it.
pub(crate) fn generated(lit: &LitStr, desc: &Description, caller: bool) -> TokenStream2 {
    Gen::new(lit, desc, caller).emit()
}

// ---------------------------------------------------------------------------
// The file
// ---------------------------------------------------------------------------

/// What a consumer of a description should do with a file that cannot be read
/// or is not valid: it is the provider's file, which they did not write.
const GET_THE_FILE: &str = "include_interface! generates code from the provider's description: use the .interface.json file the provider published, unchanged";

/// Read the description `lit` names.
fn load(lit: &LitStr) -> syn::Result<Description> {
    let path = resolve(lit)?;
    let file = lit.value();
    let bytes = std::fs::read(&path).map_err(|e| {
        syn::Error::new_spanned(
            lit,
            format!(
                "cannot read interface description {file} ({}): {e}; {GET_THE_FILE}",
                path.display()
            ),
        )
    })?;
    description::read(&bytes).map_err(|fault| {
        let head = format!(
            "{file}:{}:{}: {}: {} (expected {})",
            fault.line,
            fault.column,
            fault.rule,
            fault.message,
            quoted(&fault.expected)
        );
        let why = if rule::formattable(fault.rule) {
            "the file is valid JSON but not in the byte form a provider's export writes, so it is not the provider's file as published"
        } else {
            "the file is not a valid interface description"
        };
        syn::Error::new_spanned(lit, format!("{head}; {why}; {GET_THE_FILE}"))
    })
}

/// The path `lit` names, resolved against the directory of the source file
/// that holds the call.
fn resolve(lit: &LitStr) -> syn::Result<PathBuf> {
    anchor::beside_source(lit).map_err(|why| match why {
        Unresolved::Absolute => syn::Error::new_spanned(
            lit,
            "include_interface! takes a path relative to the source file that holds the call, not an absolute path",
        ),
        Unresolved::NoSource => syn::Error::new_spanned(
            lit,
            "cannot tell which source file holds include_interface!, so its path cannot be resolved",
        ),
        Unresolved::Cwd(e) => {
            syn::Error::new_spanned(lit, format!("cannot read the current directory: {e}"))
        }
    })
}

// ---------------------------------------------------------------------------
// What this SDK does not bind
// ---------------------------------------------------------------------------

/// Refuse a description that declares something the generated code cannot
/// hold, each declaration named, all reported together.
///
/// A path deeper than `#[wagon]` allows is refused here, by the rule and in
/// the words `#[wagon(description = …)]` uses, before any Rust type is
/// written for it. Every named type and declared error of a valid
/// description is reached from a parameter or a result, so these paths cover
/// every type the expansion writes.
fn refuse_beyond(lit: &LitStr, desc: &Description) -> syn::Result<()> {
    let file = lit.value();
    let mut faults: Vec<String> = check::deep_paths(desc)
        .into_iter()
        .map(|deep| {
            format!(
                "{file}: {}: {}, so include_interface! cannot generate it",
                deep.start, deep.message
            )
        })
        .collect();
    for m in &desc.methods {
        for p in &m.params {
            if let Some(json) = &p.default
                && let DefaultForm::Json(text) = defaults::rust_form(json, &p.schema)
                && let Err(e) = defaults::parse_json(&text)
            {
                faults.push(format!(
                    "{file}: method `{}`, parameter `{}`: the default cannot be written as #[default(json = \"...\")] ({e}); the description is valid, but its default is beyond what this SDK carries, so include_interface! cannot generate it",
                    m.name, p.name
                ));
            }
        }
    }
    let mut all: Option<syn::Error> = None;
    for message in faults {
        let e = syn::Error::new_spanned(lit, message);
        match &mut all {
            Some(all) => all.combine(e),
            None => all = Some(e),
        }
    }
    match all {
        Some(e) => Err(e),
        None => Ok(()),
    }
}

// ---------------------------------------------------------------------------
// The expansion
// ---------------------------------------------------------------------------

/// Everything the expansion is made from: the description and the Rust
/// spelling of each name in it.
struct Gen<'d> {
    lit: &'d LitStr,
    desc: &'d Description,
    /// Whether the code only calls the interface (`caller`).
    caller: bool,
    /// `<name>@<version>`, for the documentation.
    identity: String,
    /// The trait's spelling.
    interface: String,
    /// Each `$defs` entry's spelling, by its name.
    types: BTreeMap<&'d str, String>,
    /// Each listing method's error enum, by the method's name.
    error_enums: BTreeMap<&'d str, String>,
    /// The catch-all variant of every error enum.
    catch_all: String,
    /// The struct fields boxed: (struct, field).
    boxed: BTreeSet<(String, String)>,
}

impl<'d> Gen<'d> {
    fn new(lit: &'d LitStr, desc: &'d Description, caller: bool) -> Self {
        let method_wires: Vec<&str> = desc.methods.iter().map(|m| m.name.as_str()).collect();
        let method_spellings = names::members(&method_wires);
        let method_rust: Vec<&str> = method_spellings.iter().map(|s| s.text.as_str()).collect();
        let type_wires: Vec<&str> = desc.types.iter().map(|t| t.name.as_str()).collect();
        let listing: Vec<&str> = desc
            .methods
            .iter()
            .filter(|m| !m.errors.is_empty())
            .map(|m| m.name.as_str())
            .collect();
        let items = names::items(&desc.name, &method_rust, &type_wires, &listing);
        let declared: Vec<&str> = desc.errors.iter().map(|e| e.name.as_str()).collect();
        Gen {
            lit,
            desc,
            caller,
            identity: format!("{}@{}", desc.name, desc.version),
            interface: items.interface,
            types: type_wires.into_iter().zip(items.types).collect(),
            error_enums: listing.into_iter().zip(items.error_enums).collect(),
            catch_all: names::catch_all(&declared),
            boxed: boxed_fields(desc),
        }
    }

    fn ident(text: &str) -> proc_macro2::Ident {
        proc_macro2::Ident::new(text, Span::call_site())
    }

    fn doc(text: String) -> TokenStream2 {
        let text = format!(" {text}");
        quote! { #[doc = #text] }
    }

    fn emit(&self) -> TokenStream2 {
        let types = self.desc.types.iter().map(|t| match &t.form {
            NamedForm::Struct(fields) => self.emit_struct(&t.name, fields),
            NamedForm::Enum(values) => self.emit_enum(&t.name, values),
        });
        let errors = self
            .desc
            .methods
            .iter()
            .filter(|m| !m.errors.is_empty())
            .map(|m| self.emit_error_enum(m));
        let interface = self.emit_trait();
        quote! {
            #(#types)*
            #(#errors)*
            #interface
        }
    }

    /// The Rust type of a described type. `boxed` puts the named type a
    /// field holds directly in a `Box`. Built with a loop over the type's
    /// levels, which the depth limit has already bounded.
    fn rust_type(&self, ty: &model::Type, boxed: bool) -> TokenStream2 {
        enum Level {
            Option,
            List,
            Map,
        }
        let mut levels = Vec::new();
        let mut current = ty;
        loop {
            if current.nullable {
                levels.push(Level::Option);
            }
            match &current.kind {
                Kind::List(inner) => {
                    levels.push(Level::List);
                    current = inner;
                }
                Kind::Map(inner) => {
                    levels.push(Level::Map);
                    current = inner;
                }
                _ => break,
            }
        }
        let mut tokens = match &current.kind {
            Kind::Boolean => quote! { bool },
            Kind::Integer => quote! { i64 },
            Kind::Number => quote! { f64 },
            Kind::String => quote! { ::std::string::String },
            Kind::Bytes => quote! { ::caravan_rpc::Bytes },
            Kind::Ref(name) => {
                let ident = Self::ident(&self.types[name.as_str()]);
                if boxed {
                    quote! { ::std::boxed::Box<#ident> }
                } else {
                    quote! { #ident }
                }
            }
            Kind::List(_) | Kind::Map(_) => unreachable!("the loop above takes every list and map"),
        };
        for level in levels.iter().rev() {
            tokens = match level {
                Level::Option => quote! { ::std::option::Option<#tokens> },
                Level::List => quote! { ::std::vec::Vec<#tokens> },
                Level::Map => {
                    quote! { ::std::collections::BTreeMap<::std::string::String, #tokens> }
                }
            };
        }
        tokens
    }

    /// `#[wire(name = "…")]` when `rust` is not `wire`.
    fn wire_attr(rust: &str, wire: &str) -> TokenStream2 {
        if rust == wire {
            quote! {}
        } else {
            quote! { #[wire(name = #wire)] }
        }
    }

    fn serde_crate() -> TokenStream2 {
        quote! { #[serde(crate = "::caravan_rpc::__macro_support::serde")] }
    }

    fn emit_struct(&self, name: &str, fields: &[Field]) -> TokenStream2 {
        let rust = &self.types[name];
        let ident = Self::ident(rust);
        let wire = Self::wire_attr(rust, name);
        let doc = Self::doc(format!(
            "The struct `{name}` of `{}`, from `{}`.",
            self.identity,
            self.lit.value()
        ));
        let wires: Vec<&str> = fields.iter().map(|f| f.name.as_str()).collect();
        let spellings = names::members(&wires);
        let fields = fields.iter().zip(&spellings).map(|(f, s)| {
            let field = s.ident(Span::call_site());
            let ty = self.rust_type(
                &f.ty,
                self.boxed.contains(&(name.to_string(), f.name.clone())),
            );
            let mut serde = Vec::new();
            if s.text != f.name {
                let wire_name = &f.name;
                serde.push(quote! { rename = #wire_name });
            }
            let doc = if f.required {
                Self::doc(format!("`{}`: required.", f.name))
            } else {
                serde.push(quote! { default, skip_serializing_if = "::std::option::Option::is_none" });
                Self::doc(format!(
                    "`{}`: may be absent, which is the same as `null`; left off the wire when `None`.",
                    f.name
                ))
            };
            let serde = if serde.is_empty() {
                quote! {}
            } else {
                quote! { #[serde(#(#serde),*)] }
            };
            quote! {
                #doc
                #serde
                pub #field: #ty,
            }
        });
        let serde_crate = Self::serde_crate();
        quote! {
            #doc
            #[derive(
                ::core::fmt::Debug,
                ::core::clone::Clone,
                ::core::cmp::PartialEq,
                ::caravan_rpc::__macro_support::serde::Serialize,
                ::caravan_rpc::__macro_support::serde::Deserialize,
                ::caravan_rpc::WireShape,
            )]
            #serde_crate
            #wire
            pub struct #ident {
                #(#fields)*
            }
        }
    }

    fn emit_enum(&self, name: &str, values: &[String]) -> TokenStream2 {
        let rust = &self.types[name];
        let ident = Self::ident(rust);
        let wire = Self::wire_attr(rust, name);
        let doc = Self::doc(format!(
            "The enum `{name}` of `{}`, from `{}`.",
            self.identity,
            self.lit.value()
        ));
        let list: Vec<&str> = values.iter().map(String::as_str).collect();
        let variants = names::enum_variants(&list)
            .into_iter()
            .zip(values)
            .map(|(v, value)| {
                let variant = Self::ident(&v);
                let doc = Self::doc(format!("The value {}.", quoted(value)));
                quote! {
                    #doc
                    #[serde(rename = #value)]
                    #variant,
                }
            });
        let serde_crate = Self::serde_crate();
        quote! {
            #doc
            #[derive(
                ::core::fmt::Debug,
                ::core::clone::Clone,
                ::core::marker::Copy,
                ::core::cmp::PartialEq,
                ::core::cmp::Eq,
                ::core::hash::Hash,
                ::caravan_rpc::__macro_support::serde::Serialize,
                ::caravan_rpc::__macro_support::serde::Deserialize,
                ::caravan_rpc::WireShape,
            )]
            #serde_crate
            #wire
            pub enum #ident {
                #(#variants)*
            }
        }
    }

    fn emit_error_enum(&self, method: &model::Method) -> TokenStream2 {
        let ident = Self::ident(&self.error_enums[method.name.as_str()]);
        let doc = Self::doc(format!(
            "The errors the method `{}` of `{}` declares, and any other error in `{}`.",
            method.name, self.identity, self.catch_all
        ));
        let variants = method.errors.iter().map(|name| {
            let rust = names::error_variant(name);
            let variant = Self::ident(&rust);
            let wire = Self::wire_attr(&rust, name);
            let details = self.desc.error(name).and_then(|e| e.details.as_ref());
            match details {
                Some(details) => {
                    let ty = self.rust_type(details, false);
                    let doc = Self::doc(format!(
                        "The declared error `{name}`, with the provider's message and its details."
                    ));
                    quote! {
                        #doc
                        #wire
                        #variant {
                            /// The provider's message.
                            message: ::std::string::String,
                            /// The error's details.
                            details: #ty,
                        },
                    }
                }
                None => {
                    let doc = Self::doc(format!(
                        "The declared error `{name}`, with the provider's message."
                    ));
                    quote! {
                        #doc
                        #wire
                        #variant {
                            /// The provider's message.
                            message: ::std::string::String,
                        },
                    }
                }
            }
        });
        let catch_all = Self::ident(&self.catch_all);
        quote! {
            #doc
            #[derive(
                ::core::fmt::Debug,
                ::core::clone::Clone,
                ::core::cmp::PartialEq,
                ::caravan_rpc::WagonError,
            )]
            pub enum #ident {
                #(#variants)*
                /// Any other error: a code this method does not list, details
                /// that do not fit the declaration, or a transport, contract or
                /// authentication error.
                #catch_all(::caravan_rpc::RpcError),
            }
        }
    }

    fn emit_trait(&self) -> TokenStream2 {
        let ident = Self::ident(&self.interface);
        let lit = self.lit;
        let name = &self.desc.name;
        let rename = if self.interface == *name {
            quote! {}
        } else {
            quote! { , name = #name }
        };
        let (role, doc) = if self.caller {
            let key = Self::ident(args::CALLER_KEY);
            (
                quote! { , #key },
                format!(
                    "A caller of the interface `{}`, from `{}`, declared elsewhere: call it through `caravan_rpc::client::<dyn {}>()`.",
                    self.identity,
                    lit.value(),
                    self.interface
                ),
            )
        } else {
            (
                quote! {},
                format!(
                    "The interface `{}`, from `{}`: implement it to provide the interface, or get a client with `caravan_rpc::client::<dyn {}>()`.",
                    self.identity,
                    lit.value(),
                    self.interface
                ),
            )
        };
        let wagon = quote! { #[::caravan_rpc::wagon(description = #lit #rename #role)] };
        let doc = Self::doc(doc);
        let wires: Vec<&str> = self.desc.methods.iter().map(|m| m.name.as_str()).collect();
        let spellings = names::members(&wires);
        let methods = self
            .desc
            .methods
            .iter()
            .zip(&spellings)
            .map(|(m, s)| self.emit_method(m, s));
        quote! {
            #doc
            #wagon
            pub trait #ident: ::core::marker::Send + ::core::marker::Sync {
                #(#methods)*
            }
        }
    }

    fn emit_method(&self, method: &model::Method, spelling: &Spelling) -> TokenStream2 {
        let ident = spelling.ident(Span::call_site());
        let wire = Self::wire_attr(&spelling.text, &method.name);
        let doc = Self::doc(format!("The method `{}`.", method.name));
        let wires: Vec<&str> = method.params.iter().map(|p| p.name.as_str()).collect();
        let spellings = names::members(&wires);
        let params = method.params.iter().zip(&spellings).map(|(p, s)| {
            let param = s.ident(Span::call_site());
            let wire = Self::wire_attr(&s.text, &p.name);
            let ty = self.rust_type(&p.schema, false);
            let default = match &p.default {
                None => quote! {},
                Some(json) => match defaults::rust_form(json, &p.schema) {
                    DefaultForm::Expr(expr) => quote! { #[default = #expr] },
                    DefaultForm::Json(text) => quote! { #[default(json = #text)] },
                },
            };
            quote! { #default #wire #param: #ty }
        });
        let ok = match &method.result {
            Some(result) => self.rust_type(result, false),
            None => quote! { () },
        };
        let err = match self.error_enums.get(method.name.as_str()) {
            Some(name) => {
                let ident = Self::ident(name);
                quote! { #ident }
            }
            None => quote! { ::caravan_rpc::RpcError },
        };
        // A method takes the parameters the description lists, however many.
        quote! {
            #doc
            #wire
            #[allow(clippy::too_many_arguments)]
            async fn #ident(&self #(, #params)*) -> ::std::result::Result<#ok, #err>;
        }
    }
}

/// The struct fields that hold a named struct that may be null, where that
/// struct holds the field's own struct again through fields that hold
/// structs directly: `(struct, field)`.
fn boxed_fields(desc: &Description) -> BTreeSet<(String, String)> {
    let is_struct = |name: &str| {
        matches!(
            desc.named_type(name).map(|t| &t.form),
            Some(NamedForm::Struct(_))
        )
    };
    // Each struct, and the structs its fields hold directly.
    let mut holds: BTreeMap<&str, Vec<&str>> = BTreeMap::new();
    for t in &desc.types {
        if let NamedForm::Struct(fields) = &t.form {
            let direct = fields
                .iter()
                .filter_map(|f| match &f.ty.kind {
                    Kind::Ref(target) if is_struct(target) => Some(target.as_str()),
                    _ => None,
                })
                .collect();
            holds.insert(t.name.as_str(), direct);
        }
    }
    let reaches = |from: &str, to: &str| {
        let mut seen: BTreeSet<&str> = BTreeSet::new();
        let mut queue: VecDeque<&str> = VecDeque::from([from]);
        while let Some(at) = queue.pop_front() {
            if at == to {
                return true;
            }
            if seen.insert(at) {
                queue.extend(holds.get(at).into_iter().flatten().copied());
            }
        }
        false
    };
    let mut boxed = BTreeSet::new();
    for t in &desc.types {
        if let NamedForm::Struct(fields) = &t.form {
            for f in fields {
                if let Kind::Ref(target) = &f.ty.kind
                    && f.ty.nullable
                    && is_struct(target)
                    && reaches(target, &t.name)
                {
                    boxed.insert((t.name.clone(), f.name.clone()));
                }
            }
        }
    }
    boxed
}

#[cfg(test)]
mod tests {
    use std::path::Path;

    use proc_macro2::TokenTree;

    use super::*;

    /// The Rust types that hold less than the wire type they would stand
    /// for: an integer narrower than the wire's ±(2^53 − 1), `f32`, and `u8`,
    /// whose `Vec<u8>` Serde writes as integers where bytes are meant. A
    /// described wagon checks each against its description, so a generator
    /// that wrote one could build code that refuses values the description
    /// allows.
    const NARROW: [&str; 12] = [
        "u8", "i8", "u16", "i16", "u32", "i32", "u64", "usize", "isize", "f32", "u128", "i128",
    ];

    /// Every identifier in `tokens`, groups included, with a work list.
    fn idents(tokens: TokenStream2) -> Vec<String> {
        let mut out = Vec::new();
        let mut work = vec![tokens];
        while let Some(stream) = work.pop() {
            for tt in stream {
                match tt {
                    TokenTree::Group(g) => work.push(g.stream()),
                    TokenTree::Ident(i) => out.push(i.to_string()),
                    _ => {}
                }
            }
        }
        out
    }

    /// The code is generated from every valid description the repository
    /// holds, and none of it names a narrow type: integers are `i64`,
    /// numbers `f64` and bytes `caravan_rpc::Bytes`, at every depth.
    #[test]
    fn generated_code_names_only_the_wire_wide_types() {
        // `rpc/`, from `rpc/rust/caravan-rpc-macros`.
        let rpc = Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
        let dirs = [
            "../conformance/wire/testdata/canonical/accept",
            "../conformance/testdata/descriptions",
            "../testdata/interface/schema/accept",
            "../testdata/interface/semantic",
            "rust/caravan-rpc/tests/generate",
            "rust/caravan-rpc/tests/trybuild/descriptions",
            "rust/caravan-rpc/tests/matrix",
        ];
        let mut failures = Vec::new();
        let mut generated = 0;
        let mut wide = 0;
        for dir in dirs {
            let dir = rpc.join(dir);
            let mut names: Vec<_> = std::fs::read_dir(&dir)
                .unwrap_or_else(|e| panic!("read {}: {e}", dir.display()))
                .map(|entry| entry.expect("a directory entry").path())
                .filter(|p| p.to_string_lossy().ends_with(".interface.json"))
                .collect();
            names.sort();
            let mut here = 0;
            for path in names {
                let bytes = std::fs::read(&path).expect("a description");
                let Ok(desc) = description::read(&bytes) else {
                    continue;
                };
                let lit = LitStr::new(&path.display().to_string(), Span::call_site());
                if refuse_beyond(&lit, &desc).is_err() {
                    continue;
                }
                for ident in idents(Gen::new(&lit, &desc, false).emit()) {
                    if NARROW.contains(&ident.as_str()) {
                        failures.push(format!("{}: {ident}", path.display()));
                    }
                    if ident == "i64" || ident == "f64" || ident == "Bytes" {
                        wide += 1;
                    }
                }
                here += 1;
            }
            assert!(here > 0, "no description generated from {}", dir.display());
            generated += here;
        }
        assert!(failures.is_empty(), "narrow types in generated code:\n{}", failures.join("\n"));
        assert!(generated >= 40, "{generated} descriptions generated");
        assert!(wide > 0, "the corpus has integers, numbers or bytes");
    }
}
