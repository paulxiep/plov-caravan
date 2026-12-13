//! The export entry of a described wagon: what
//! `caravan_rpc::export::<dyn Trait>(version)` needs to write the description
//! from the trait's Rust declarations (the implementation of
//! `caravan_rpc::__macro_support::export::Described` for `dyn Trait`), and the
//! describing implementations `#[derive(WireShape)]` emits for the structs and
//! enums a description names (`describe_struct`, `describe_enum` and
//! `describe_refused`, which the derive calls).
//!
//! The entry reads nothing from the description file: an export build may run
//! with the file missing or out of date. It states the trait's methods in
//! declared order, each with its parameters' wire names and owned types, its
//! result (left out for `()`), and the error type, and the runtime builds the
//! description from the types' own implementations.

use proc_macro2::TokenStream as TokenStream2;
use quote::quote;
use syn::spanned::Spanned;
use syn::{Ident, Type};

use crate::anchor::Described;
use crate::check;
use crate::defaults;
use crate::description::model::Json;
use crate::expand::{MethodSpec, ParamSpec};

/// What the export entry is made from.
pub(crate) struct Input<'a> {
    pub(crate) described: Option<&'a Described>,
    /// The interface name on the wire.
    pub(crate) interface: &'a str,
    pub(crate) trait_ident: &'a Ident,
    pub(crate) methods: &'a [MethodSpec],
}

fn sdk() -> TokenStream2 {
    quote! { ::caravan_rpc::__macro_support }
}

/// The items the export of `input`'s trait needs; nothing for a wagon with no
/// description.
pub(crate) fn emit(input: &Input<'_>) -> TokenStream2 {
    let Some(described) = input.described else {
        return quote! {};
    };
    let sdk = sdk();
    let trait_ident = input.trait_ident;
    let interface = input.interface;
    let (file, file_problem) = match described.path.to_str() {
        Some(path) => (path.to_string(), None),
        None => (
            String::new(),
            Some("the description path is not valid UTF-8, so it cannot be written"),
        ),
    };
    let refuse_file =
        file_problem.map(|message| quote! { #sdk::export::Collector::refuse(__c, #message); });
    let shown = described.file();
    let methods = input.methods.iter().map(|m| emit_method(m, &shown));
    quote! {
        const _: () = {
            impl #sdk::export::Described for dyn #trait_ident {
                const NAME: &'static str = #interface;
                const FILE: &'static str = #file;
                fn describe_methods(__c: &mut #sdk::export::Collector) {
                    #refuse_file
                    #(#methods)*
                }
            }
        };
    }
}

/// One method: its parameters, its result and its error type. `file` is the
/// description file as the attribute writes it, for messages.
fn emit_method(method: &MethodSpec, file: &str) -> TokenStream2 {
    let sdk = sdk();
    let name = &method.wire_name;
    let params = method
        .params
        .iter()
        .enumerate()
        .map(|(i, p)| param_statement(method, i, p, file));
    let result = if matches!(&method.ok_ty, Type::Tuple(t) if t.elems.is_empty()) {
        quote! {}
    } else {
        let ok = &method.ok_ty;
        quote! { #sdk::export::Collector::result(__c, <#ok as #sdk::export::Describe>::describe); }
    };
    let err = &method.err_ty;
    quote! {
        #sdk::export::Collector::begin_method(__c, #name);
        #(#params)*
        #result
        #sdk::export::Collector::method_errors(
            __c,
            <#err as #sdk::export::DescribeErrors>::describe_errors,
        );
        #sdk::export::Collector::end_method(__c);
    }
}

/// The statements that record one parameter: its wire name, the description
/// of its owned type, and its default as an `Option<serde_json::Value>`.
///
/// The default's JSON value comes from the same converter the build's check
/// compares with the file (`defaults::exported_default`), so an export writes
/// the value the next checked build accepts. A default it cannot read is a
/// build error, as it is in a checked build.
///
/// Before the file is written, the default is checked against the Rust types
/// that receive it by the very checks an ordinary build raises
/// (`check::default_checks`, on the same value and the same types), run here
/// when the export runs: a disagreement refuses the export, with the
/// ordinary build's message after the place. So whatever an export writes,
/// the next ordinary build accepts, and what it refuses, that build would
/// refuse too.
fn param_statement(method: &MethodSpec, index: usize, param: &ParamSpec, file: &str) -> TokenStream2 {
    let sdk = sdk();
    let name = &param.wire_name;
    let ty = &param.owned_ty;
    let describe = quote! { <#ty as #sdk::export::Describe>::describe };
    let default = match defaults::exported_default(param) {
        Ok(tokens) => tokens,
        Err(e) => return e.to_compile_error(),
    };
    let checks = match defaults::param_read(param) {
        Some(Ok(readings))
            if readings
                .each()
                .any(|(json, claims)| has_number(json) || !claims.is_empty()) =>
        {
            let span = param.orig_ty.span();
            let prefix = format!("__CaravanE{index}_");
            let site = check::default_site(file, method, param);
            // The first refusal, as an ordinary build tells it, of the
            // reading the export records.
            let (items, Some(verdict)) =
                check::reading_checks(&param.wire_ty(), &readings, span, &prefix, &site)
            else {
                return quote! { #sdk::export::Collector::param(__c, #name, #describe, #default); };
            };
            // The verdict is a constant, evaluated as the build compiles the
            // export: at run time it is one value, whatever the number of
            // checks, rather than a frame that holds each check's message.
            quote! {
                {
                    #(#items)*
                    #[allow(long_running_const_eval)]
                    const __CARAVAN_VERDICT: #sdk::check::Verdict = #verdict;
                    if let ::core::result::Result::Err(__m) = __CARAVAN_VERDICT {
                        #sdk::export::Collector::refuse(__c, #sdk::check::Msg::as_str(&__m));
                    }
                }
            }
        }
        _ => quote! {},
    };
    quote! {
        #sdk::export::Collector::param(__c, #name, #describe, #default);
        #checks
    }
}

/// Whether a JSON value holds a number anywhere, the only values the checks
/// of a default examine.
fn has_number(json: &Json) -> bool {
    let mut work = vec![json];
    while let Some(value) = work.pop() {
        match value {
            Json::Number(_) => return true,
            Json::Array(items) => work.extend(items),
            Json::Object(members) => work.extend(members.iter().map(|(_, v)| v)),
            _ => {}
        }
    }
    false
}

// ---------------------------------------------------------------------------
// The derives
// ---------------------------------------------------------------------------

/// One field of a struct, as `#[derive(WireShape)]` knows it.
pub(crate) struct DescribedField<'a> {
    /// The name on the wire.
    pub(crate) wire: &'a str,
    pub(crate) ty: &'a Type,
    /// False for a field that may be left out.
    pub(crate) required: bool,
}

/// The `Describe` implementation of a struct with `#[derive(WireShape)]`.
pub(crate) fn describe_struct(ident: &Ident, fields: &[DescribedField<'_>]) -> TokenStream2 {
    let sdk = sdk();
    let fields = fields.iter().map(|f| {
        let (wire, ty, required) = (f.wire, f.ty, f.required);
        quote! {
            #sdk::export::Collector::field(__c, #wire, #required, <#ty as #sdk::export::Describe>::describe)
        }
    });
    describe_named(
        ident,
        quote! { #sdk::model::NamedType::Struct(::std::vec![#(#fields),*]) },
    )
}

/// The `Describe` implementation of an enum with `#[derive(WireShape)]`:
/// `values` are its wire values.
pub(crate) fn describe_enum(ident: &Ident, values: &[String]) -> TokenStream2 {
    let sdk = sdk();
    describe_named(
        ident,
        quote! {
            #sdk::model::NamedType::Enum(::std::vec![#(
                <::std::string::String as ::core::convert::From<&str>>::from(#values)
            ),*])
        },
    )
}

/// The `Describe` implementation of a type whose `#[derive(WireShape)]` was
/// refused: the refusal is the one error the author sees, and an export built
/// from it would only repeat it.
pub(crate) fn describe_refused(ident: &Ident) -> TokenStream2 {
    let sdk = sdk();
    quote! {
        impl #sdk::export::Describe for #ident {
            fn describe(__c: &mut #sdk::export::Collector) -> #sdk::model::Type {
                #sdk::export::Collector::refuse(__c, "this type's #[derive(WireShape)] was refused");
                #sdk::model::Type::new(#sdk::model::TypeKind::String)
            }
        }
    }
}

fn describe_named(ident: &Ident, body: TokenStream2) -> TokenStream2 {
    let sdk = sdk();
    quote! {
        impl #sdk::export::Describe for #ident {
            fn describe(__c: &mut #sdk::export::Collector) -> #sdk::model::Type {
                #sdk::export::Collector::named::<#ident>(
                    __c,
                    <#ident as #sdk::shape::WireType>::NAME,
                    |__c| #body,
                )
            }
        }
    }
}
