//! Procedural macros for the Caravan RPC Wire 2 SDK.
//!
//! Each entry point here delegates to a module:
//!
//! | Entry | Module |
//! |---|---|
//! | `#[wagon]` | [`args`] parses its arguments; [`expand`] expands the trait, with hooks into [`anchor`], [`check`], [`presence`] and [`export`] for a described wagon |
//! | `#[derive(WireShape)]` | [`shape`] |
//! | `#[derive(WagonError)]` | [`wagon_error`] |
//! | `include_interface!` | [`generate`] |
//!
//! [`description`] reads a description file's bytes into its model, and
//! [`defaults`] compares a parameter default written in Rust with the file's.

#![forbid(unsafe_code)]

use proc_macro::TokenStream;
use syn::{DeriveInput, ItemTrait, parse_macro_input};

mod anchor;
mod args;
mod check;
mod defaults;
mod description;
mod expand;
mod export;
mod generate;
mod kept;
#[cfg(test)]
mod messages;
mod presence;
mod shape;
#[cfg(test)]
mod sizes;
mod wagon_error;

/// Mark a trait as a Caravan RPC Wire 2 seam interface.
///
/// Supported forms:
/// - `#[wagon]` — enforces the Wire 2 contract, generates the client and the
///   server adapters, registers `WagonMetadata`, and makes `dyn Trait`
///   `caravan_rpc::Servable`: this code declares the interface, so it may
///   provide and serve it.
/// - `#[wagon(description = "<file>.interface.json")]` — as `#[wagon]`, and the
///   build checks the trait and every type it reaches against the description,
///   a path relative to the source file that holds the attribute.
/// - `#[wagon(name = "<Name>")]`, beside either form — the interface name on
///   the wire, for a name the trait cannot have (`Self`).
///
/// `#[wagon(local)]` and `#[wagon(identity)]` are retired: every wagon can be
/// called across processes. An interface that must stay in its process is an
/// ordinary trait, without `#[wagon]`.
///
/// A method or a parameter whose wire name Rust cannot spell (`self`) takes
/// `#[wire(name = "…")]`: `#[wire(name = "self")] fn self_(&self)`, or
/// `fn f(&self, #[wire(name = "self")] self_: String)`. The wire carries that
/// name; Rust code, the call builders included, uses the Rust name. A
/// method's `#[wire(name = "…")]` is read on a wagon with a description; on
/// one without, the macro reads no attribute of a method and leaves each to
/// the compiler, so an attribute macro of any name keeps working there.
///
/// A call builder's optional setters use the parameter names. For an optional
/// parameter named `send`, use `._send(value)` and dispatch with `.send()`.
#[proc_macro_attribute]
pub fn wagon(attrs: TokenStream, item: TokenStream) -> TokenStream {
    let args = match args::parse_wagon_args(attrs.into()) {
        Ok(args) => args,
        Err(e) => return e.to_compile_error().into(),
    };
    let parsed = parse_macro_input!(item as ItemTrait);
    match expand::expand(args, parsed) {
        Ok(ts) => ts.into(),
        Err(e) => e.to_compile_error().into(),
    }
}

/// State a struct's or an enum's wire shape, for the checks of a described
/// wagon (`#[wagon(description = "…")]`).
///
/// A field must be present unless it has `#[serde(default)]`, which is allowed
/// only on an `Option<T>` field. Serde attributes that change the value's
/// shape on the wire are refused. `#[wire(name = "…")]` on the type gives its
/// name in the description when Rust cannot spell it (`Self`).
#[proc_macro_derive(WireShape, attributes(serde, wire))]
pub fn derive_wire_shape(input: TokenStream) -> TokenStream {
    let input = parse_macro_input!(input as DeriveInput);
    shape::derive_or_report(input).into()
}

/// Declare a method's errors: an enum with one variant per declared error,
/// `Name { message: String }` or `Name { message: String, details: T }`, and
/// one catch-all variant holding `RpcError`.
#[proc_macro_derive(WagonError, attributes(wire))]
pub fn derive_wagon_error(input: TokenStream) -> TokenStream {
    let input = parse_macro_input!(input as DeriveInput);
    wagon_error::derive_or_report(input).into()
}

/// Generate the types, the error enums and a described trait from a
/// description file: `include_interface!("payments.interface.json")`, the
/// path relative to the source file that holds the call. The code declares
/// the interface, so it may provide and serve it.
///
/// `include_interface!("payments.interface.json", caller)` generates code that
/// can only call an interface declared elsewhere: the same types and trait,
/// with its client, and no `caravan_rpc::Servable` and no server routes.
#[proc_macro]
pub fn include_interface(input: TokenStream) -> TokenStream {
    match generate::expand(input.into()) {
        Ok(ts) => ts.into(),
        Err(e) => e.to_compile_error().into(),
    }
}
