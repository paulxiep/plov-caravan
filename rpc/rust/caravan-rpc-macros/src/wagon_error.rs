//! `#[derive(WagonError)]` on a method's error enum: its declared errors.
//!
//! ```ignore
//! #[derive(Debug, WagonError)]
//! pub enum ChargeError {
//!     CardDeclined { message: String, details: CardDeclinedDetails },
//!     LimitExceeded { message: String },
//!     Other(RpcError),
//! }
//! ```
//!
//! Each declared error is a variant with named fields: `message: String`
//! always, and `details: T` when the description declares details for it. Its
//! name is the error's name and its code on the wire (`#[wire(name = "…")]` on
//! the variant for a name Rust cannot spell). Exactly one more variant holds
//! `RpcError`: the catch-all.
//!
//! Which variant is the catch-all is decided by its shape alone: the one
//! tuple variant with a single field written `RpcError`. Its name does not
//! matter, and a declared error may be named `Other` (a variant with named
//! fields, so never the catch-all).
//!
//! The derive implements:
//! - `WireError`: the variant's code, its `message`, and its `details`;
//!   the catch-all's own code, message and details. A provider that returns
//!   the catch-all sends the `RpcError` it holds, so it can send any code with
//!   any details. Details that cannot be encoded for the wire (an integer
//!   outside ±(2^53 − 1)) are the provider's bug: the call fails as an
//!   internal error instead of sending the error without them;
//! - `From<RpcError>`: a remote error whose code is a declared error's becomes
//!   that variant with the provider's message unchanged, when its details fit
//!   the declaration (absent or `null` for an error without details, decoding
//!   as the type for one with details, every field the type requires present
//!   at any depth, as `WireType::PRESENCE` states); anything else arrives in the
//!   catch-all with its code, message and raw details, and is not a decoding
//!   failure: a code the enum does not have, a declared code whose details do
//!   not decode, a code declared with details that arrives with none, a code
//!   declared without details that arrives with some. An error that is not a
//!   remote one (transport, contract, authentication) arrives there as it is.
//!   A wire client decodes the details from their JSON text as it arrived
//!   (the hidden `FromCallFailure`), so each number keeps its token: the
//!   integer token `-0` is the integer 0, where `RpcRemoteError::details`, a
//!   `serde_json::Value`, holds the float negative zero; `From<RpcError>`
//!   decodes them from that `Value`;
//! - `Display`: the message (the catch-all's `RpcError` display);
//! - `std::error::Error`, with the catch-all's `RpcError` as the source;
//! - the declared errors, for a described wagon's checks.
//!
//! The enum derives `Debug` itself (`std::error::Error` needs it). It does not
//! derive `thiserror::Error` as well: that would give `Display` twice.

use proc_macro2::TokenStream as TokenStream2;
use quote::{format_ident, quote};
use syn::{Data, DeriveInput, Fields, Type};

use crate::args;
use crate::expand::unraw_ident_string;

struct Declared {
    variant: syn::Ident,
    rust: String,
    wire: String,
    details: Option<Type>,
}

/// Expand `#[derive(WagonError)]`. A refused enum still gets the impls a
/// wagon's bounds and checks ask for, marked refused, so that the refusal is
/// the one error the author sees.
pub(crate) fn derive_or_report(input: DeriveInput) -> TokenStream2 {
    let ident = input.ident.clone();
    let generic = !input.generics.params.is_empty();
    match derive(input) {
        Ok(ts) => ts,
        Err(e) => {
            let error = e.to_compile_error();
            if generic {
                return error;
            }
            let rust_name = unraw_ident_string(&ident);
            let shape = quote! { ::caravan_rpc::__macro_support::shape };
            quote! {
                #error
                const _: () = {
                    impl #shape::DeclaredErrors for #ident {
                        const RUST_NAME: &'static str = #rust_name;
                        const ERRORS: &'static [#shape::ErrorInfo] = &[];
                        const REFUSED: bool = true;
                    }
                    impl ::caravan_rpc::__macro_support::export::DescribeErrors for #ident {
                        fn describe_errors(
                            _: &mut ::caravan_rpc::__macro_support::export::Collector,
                        ) -> ::std::vec::Vec<::std::string::String> {
                            ::std::vec::Vec::new()
                        }
                    }
                    impl ::std::convert::From<::caravan_rpc::RpcError> for #ident {
                        fn from(_: ::caravan_rpc::RpcError) -> Self {
                            ::core::unreachable!("a refused #[derive(WagonError)] is never built")
                        }
                    }
                    impl ::std::fmt::Display for #ident {
                        fn fmt(&self, _: &mut ::std::fmt::Formatter<'_>) -> ::std::fmt::Result {
                            ::core::unreachable!("a refused #[derive(WagonError)] is never built")
                        }
                    }
                };
            }
        }
    }
}

fn derive(input: DeriveInput) -> syn::Result<TokenStream2> {
    let ident = &input.ident;
    if !input.generics.params.is_empty() {
        return Err(syn::Error::new_spanned(
            &input.generics,
            "WagonError: an error enum has no type parameters and no lifetimes: its variants hold the provider's message and typed details, owned",
        ));
    }
    let Data::Enum(data) = &input.data else {
        return Err(syn::Error::new_spanned(
            ident,
            "WagonError: a method's declared errors are an enum: one variant per declared error, and one catch-all variant holding RpcError, e.g. `Other(RpcError)`",
        ));
    };

    if let Some(attr) = input.attrs.iter().find(|a| args::is_wire_attr(a)) {
        return Err(syn::Error::new_spanned(
            attr,
            "WagonError: #[wire(name = \"...\")] goes on a variant, to name the declared error it stands for",
        ));
    }

    let mut declared: Vec<Declared> = Vec::new();
    let mut catch_all: Option<syn::Ident> = None;
    let has_catch_all = data.variants.iter().any(|v| {
        matches!(&v.fields, Fields::Unnamed(f) if f.unnamed.len() == 1 && is_rpc_error(&f.unnamed[0].ty))
    });
    for variant in &data.variants {
        let rust = unraw_ident_string(&variant.ident);
        for field in variant.fields.iter() {
            if let Some(attr) = field.attrs.iter().find(|a| args::is_wire_attr(a)) {
                return Err(syn::Error::new_spanned(
                    attr,
                    "WagonError: #[wire(name = \"...\")] goes on a variant, not on a field",
                ));
            }
        }
        match &variant.fields {
            Fields::Unnamed(fields)
                if fields.unnamed.len() == 1 && is_rpc_error(&fields.unnamed[0].ty) =>
            {
                if let Some(attr) = variant.attrs.iter().find(|a| args::is_wire_attr(a)) {
                    return Err(syn::Error::new_spanned(
                        attr,
                        format!(
                            "WagonError: `{rust}` is the catch-all: it holds any error code, so it has no error name to give"
                        ),
                    ));
                }
                if let Some(first) = &catch_all {
                    return Err(syn::Error::new_spanned(
                        &variant.ident,
                        format!(
                            "WagonError: `{first}` already holds RpcError; an error enum has one catch-all variant"
                        ),
                    ));
                }
                catch_all = Some(variant.ident.clone());
            }
            // A tuple variant of one field not written `RpcError`, in an enum
            // with no catch-all, may be the catch-all through an alias, or a
            // declared error: no one spelling corrects both, so the facts
            // alone. Beside a catch-all it is a declared error.
            Fields::Unnamed(fields) if fields.unnamed.len() == 1 && !has_catch_all => {
                return Err(syn::Error::new_spanned(
                    variant,
                    format!(
                        "WagonError: `{rust}` is a tuple variant whose field is not written `RpcError`: the catch-all is the one tuple variant whose one field is written `RpcError` or a path ending in `RpcError` (a type alias of it is not seen as one), and a declared error is a variant with named fields, `message: String` and, when the description declares details, `details`"
                    ),
                ));
            }
            // A declared error with no details is advised first: a
            // description that declares details says so in its own check.
            Fields::Unnamed(_) | Fields::Unit => {
                return Err(syn::Error::new_spanned(
                    variant,
                    format!(
                        "WagonError: declared error `{rust}` carries the provider's message in a named field; write `{rust} {{ message: String }}`"
                    ),
                ));
            }
            Fields::Named(fields) => {
                let mut message = false;
                let mut details: Option<Type> = None;
                for field in &fields.named {
                    let name = field
                        .ident
                        .as_ref()
                        .map(unraw_ident_string)
                        .unwrap_or_default();
                    match name.as_str() {
                        "message" if is_string(&field.ty) => message = true,
                        "message" => {
                            return Err(syn::Error::new_spanned(
                                &field.ty,
                                format!(
                                    "WagonError: `{rust}`'s message is a String: write `message: String`"
                                ),
                            ));
                        }
                        "details" => details = Some(field.ty.clone()),
                        _ => {
                            return Err(syn::Error::new_spanned(
                                field,
                                format!(
                                    "WagonError: a declared error has two fields, `message: String` and, when the description declares details, `details: T`; `{rust}` has `{name}`"
                                ),
                            ));
                        }
                    }
                }
                if !message {
                    let details_text = match &details {
                        Some(ty) => {
                            format!(", details: {}", quote! { #ty }.to_string().replace(' ', ""))
                        }
                        None => String::new(),
                    };
                    return Err(syn::Error::new_spanned(
                        variant,
                        format!(
                            "WagonError: declared error `{rust}` carries the provider's message: write `{rust} {{ message: String{details_text} }}`"
                        ),
                    ));
                }
                let given = args::wire_name(&variant.attrs)?;
                let wire = match &given {
                    Some(lit) => lit.value(),
                    None => rust.clone(),
                };
                if !args::is_type_name(&wire) {
                    return Err(match &given {
                        Some(lit) => syn::Error::new_spanned(
                            lit,
                            format!(
                                "WagonError: the error name {wire:?} does not match ^[A-Z][A-Za-z0-9]*$"
                            ),
                        ),
                        None => syn::Error::new_spanned(
                            &variant.ident,
                            format!(
                                "WagonError: the variant's name is the error's name unless `#[wire(name = \"...\")]` on the variant gives another, and {wire:?} does not match ^[A-Z][A-Za-z0-9]*$"
                            ),
                        ),
                    });
                }
                if declared.iter().any(|d| d.wire == wire) {
                    return Err(syn::Error::new_spanned(
                        &variant.ident,
                        format!("WagonError: two variants have the error name {wire:?}"),
                    ));
                }
                declared.push(Declared {
                    variant: variant.ident.clone(),
                    rust,
                    wire,
                    details,
                });
            }
        }
    }
    let Some(catch_all) = catch_all else {
        return Err(syn::Error::new_spanned(
            ident,
            "WagonError: an error enum has one catch-all variant, where an error code this caller does not know, or details that do not fit, arrive, and this one has none; write `Other(caravan_rpc::RpcError)` as a variant",
        ));
    };

    let rpc = quote! { ::caravan_rpc::RpcError };
    let shape = quote! { ::caravan_rpc::__macro_support::shape };
    let rust_name = unraw_ident_string(ident);

    let infos = declared.iter().map(|d| {
        let (wire, rust, has) = (&d.wire, &d.rust, d.details.is_some());
        quote! { #shape::ErrorInfo { wire: #wire, rust: #rust, details: #has } }
    });
    // The export: each declared error, with the description of its details.
    let export = quote! { ::caravan_rpc::__macro_support::export };
    let describe_each = declared.iter().map(|d| {
        let wire = &d.wire;
        match &d.details {
            None => quote! {
                #export::Collector::declared_error(__collector, #wire, ::std::option::Option::None)
            },
            Some(ty) => quote! {
                #export::Collector::declared_error(
                    __collector,
                    #wire,
                    ::std::option::Option::Some(<#ty as #export::Describe>::describe),
                )
            },
        }
    });
    let details_impls = declared.iter().enumerate().filter_map(|(i, d)| {
        d.details.as_ref().map(|ty| {
            // Details are written by Serde as they are, so a `Vec<u8>` in
            // them is a list of integers, never bytes: refused.
            let place = format!(
                "WagonError: the details type of `{rust_name}::{}`",
                d.rust
            );
            let refuse = crate::shape::raise_bytes(
                syn::spanned::Spanned::span(ty),
                &quote! { #ty },
                &place,
                "write `caravan_rpc::Bytes` there",
            );
            quote! {
                impl #shape::ErrorDetails<#i> for #ident {
                    type Ty = #ty;
                }
                #refuse
            }
        })
    });

    let from_arms = declared.iter().map(|d| {
        let (variant, wire) = (&d.variant, &d.wire);
        match &d.details {
            // Details absent and `null` are one thing on the wire.
            None => quote! {
                #wire if ::core::matches!(
                    &__remote.details,
                    ::std::option::Option::None
                        | ::std::option::Option::Some(::caravan_rpc::__macro_support::serde_json::Value::Null)
                ) => {
                    return #ident::#variant {
                        message: ::std::clone::Clone::clone(&__remote.message),
                    };
                }
            },
            Some(ty) => quote! {
                #wire => {
                    // Written without let-chains: the generated code builds
                    // in the author's edition.
                    let __decoded = match &__remote.details {
                        ::std::option::Option::Some(::caravan_rpc::__macro_support::serde_json::Value::Null) => {
                            ::std::option::Option::None
                        }
                        ::std::option::Option::Some(__raw) => {
                            // Decoded as an argument or a result is, from the
                            // text as it arrived when the call has it (the
                            // `Value` reads the integer token `-0` as the
                            // float negative zero): a field the type requires
                            // must be present, at any depth
                            // (`wire/interface.md` §5), so details that lack
                            // one do not decode.
                            let __text = match __details_text {
                                ::std::option::Option::Some(__text) => {
                                    ::std::result::Result::Ok(
                                        <::std::string::String as ::core::convert::From<&str>>::from(__text),
                                    )
                                }
                                ::std::option::Option::None => {
                                    ::caravan_rpc::__macro_support::serde_json::to_string(__raw)
                                }
                            };
                            match __text {
                                ::std::result::Result::Ok(__text) => {
                                    ::std::result::Result::ok(
                                        ::caravan_rpc::__macro_support::presence::decode::<#ty>(
                                            &__text,
                                            <#ty as #shape::WireType>::PRESENCE,
                                        ),
                                    )
                                }
                                ::std::result::Result::Err(_) => ::std::option::Option::None,
                            }
                        }
                        ::std::option::Option::None => ::std::option::Option::None,
                    };
                    if let ::std::option::Option::Some(__details) = __decoded {
                        return #ident::#variant {
                            message: ::std::clone::Clone::clone(&__remote.message),
                            details: __details,
                        };
                    }
                }
            },
        }
    });

    let code_arms = declared.iter().map(|d| {
        let (variant, wire) = (&d.variant, &d.wire);
        quote! {
            #ident::#variant { .. } => <::std::string::String as ::core::convert::From<&str>>::from(#wire),
        }
    });
    let message_arms = declared.iter().map(|d| {
        let variant = &d.variant;
        quote! { #ident::#variant { message, .. } => ::std::clone::Clone::clone(message), }
    });
    let details_arms = declared.iter().map(|d| {
        let (variant, wire) = (&d.variant, &d.wire);
        match &d.details {
            None => quote! { #ident::#variant { .. } => ::std::option::Option::None, },
            Some(_) => quote! {
                #ident::#variant { details, .. } => {
                    match ::caravan_rpc::codec::to_wire_value(details) {
                        ::std::result::Result::Ok(__value) => ::std::option::Option::Some(__value),
                        // Sending the error without its details would send an
                        // error the provider did not mean; fail the call.
                        ::std::result::Result::Err(__e) => ::core::panic!(
                            "the details of {} cannot be encoded for the wire: {}",
                            #wire,
                            __e
                        ),
                    }
                }
            },
        }
    });
    let display_arms = declared.iter().map(|d| {
        let variant = &d.variant;
        quote! { #ident::#variant { message, .. } => ::std::fmt::Formatter::write_str(__f, message), }
    });
    let inner = format_ident!("__caravan_inner");

    Ok(quote! {
        const _: () = {
            impl #shape::DeclaredErrors for #ident {
                const RUST_NAME: &'static str = #rust_name;
                const ERRORS: &'static [#shape::ErrorInfo] = &[#(#infos),*];
            }
            #(#details_impls)*

            impl #export::DescribeErrors for #ident {
                fn describe_errors(
                    __collector: &mut #export::Collector,
                ) -> ::std::vec::Vec<::std::string::String> {
                    ::std::vec![#(#describe_each),*]
                }
            }

            /// `__error` as this enum's variant; `__details_text` is the
            /// details' JSON text as the call received it, when it has it.
            fn __caravan_from_remote(
                __error: #rpc,
                __details_text: ::std::option::Option<&str>,
            ) -> #ident {
                let _ = __details_text;
                if let #rpc::Remote(__remote) = &__error {
                    match ::std::string::String::as_str(&__remote.code) {
                        #(#from_arms)*
                        _ => {}
                    }
                }
                #ident::#catch_all(__error)
            }

            impl ::std::convert::From<#rpc> for #ident {
                fn from(__error: #rpc) -> Self {
                    __caravan_from_remote(__error, ::std::option::Option::None)
                }
            }

            impl ::caravan_rpc::__macro_support::FromCallFailure for #ident {
                fn from_call_failure(__failure: ::caravan_rpc::__macro_support::CallFailure) -> Self {
                    let (__error, __text) =
                        ::caravan_rpc::__macro_support::CallFailure::into_parts(__failure);
                    __caravan_from_remote(
                        __error,
                        ::std::option::Option::as_deref(&__text),
                    )
                }
            }

            impl ::caravan_rpc::WireError for #ident {
                fn wire_code(&self) -> ::std::string::String {
                    match self {
                        #(#code_arms)*
                        #ident::#catch_all(#inner) => ::caravan_rpc::WireError::wire_code(#inner),
                    }
                }

                fn wire_message(&self) -> ::std::string::String {
                    match self {
                        #(#message_arms)*
                        #ident::#catch_all(#inner) => ::caravan_rpc::WireError::wire_message(#inner),
                    }
                }

                fn wire_details(&self) -> ::std::option::Option<::caravan_rpc::__macro_support::serde_json::Value> {
                    match self {
                        #(#details_arms)*
                        #ident::#catch_all(#inner) => ::caravan_rpc::WireError::wire_details(#inner),
                    }
                }

                fn __caravan_take_details(&mut self) -> ::std::option::Option<::caravan_rpc::__macro_support::serde_json::Value> {
                    match self {
                        #ident::#catch_all(#inner) => ::caravan_rpc::WireError::__caravan_take_details(#inner),
                        _ => ::caravan_rpc::WireError::wire_details(self),
                    }
                }
            }

            impl ::std::fmt::Display for #ident {
                fn fmt(&self, __f: &mut ::std::fmt::Formatter<'_>) -> ::std::fmt::Result {
                    match self {
                        #(#display_arms)*
                        #ident::#catch_all(#inner) => ::std::fmt::Display::fmt(#inner, __f),
                    }
                }
            }

            impl ::std::error::Error for #ident {
                fn source(&self) -> ::std::option::Option<&(dyn ::std::error::Error + 'static)> {
                    match self {
                        #ident::#catch_all(#inner) => ::std::option::Option::Some(#inner),
                        _ => ::std::option::Option::None,
                    }
                }
            }
        };
    })
}

/// Whether `ty` is written `RpcError` (or a path ending in it).
fn is_rpc_error(ty: &Type) -> bool {
    matches!(ty, Type::Path(p) if p.qself.is_none() && p.path.segments.last().is_some_and(|s| s.ident == "RpcError" && s.arguments.is_empty()))
}

/// Whether `ty` is written `String` (or a path ending in it).
fn is_string(ty: &Type) -> bool {
    matches!(ty, Type::Path(p) if p.qself.is_none() && p.path.segments.last().is_some_and(|s| s.ident == "String" && s.arguments.is_empty()))
}
