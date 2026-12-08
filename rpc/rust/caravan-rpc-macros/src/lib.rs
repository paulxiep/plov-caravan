//! Procedural macros for the Caravan RPC Wire 2 SDK.
//!
//! `#[wagon]` enforces the Wire 2 trait contract at compile time:
//! - Every method must take `&self` and return `Result<T, E>` where
//!   `E: From<caravan_rpc::RpcError> + std::fmt::Display`.
//! - Every method in a trait must be uniformly sync or uniformly `async fn`.
//! - Parameters may be owned or supported borrowed types (`&str`, `&[u8]`,
//!   `&[&str]`, `&[T]`, or `&T` where `T` contains no references/lifetimes).
//! - Optional parameters are marked with `#[default = <expr>]`.
//! - Traits that cannot cross the wire must be marked explicitly with
//!   `#[wagon(local)]` (or the deprecated alias `#[wagon(identity)]`), which
//!   registers `WagonMetadata { local_only: true }` via `inventory`.

#![forbid(unsafe_code)]

use proc_macro::TokenStream;
use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::{format_ident, quote};
use syn::spanned::Spanned;
use syn::{
    Attribute, Expr, FnArg, GenericArgument, Ident, ItemTrait, Meta, Pat, PathArguments,
    ReturnType, TraitItem, TraitItemFn, Type, parse_macro_input,
};

#[derive(Clone, Copy, PartialEq, Eq)]
enum TraitMode {
    Sync,
    Async,
}

enum CarrierShape {
    /// No `Vec<u8>` anywhere in this type; pass through directly.
    Identity(TokenStream2),
    /// Direct `Vec<u8>` <-> `::caravan_rpc::codec::Bytes`.
    Bytes,
    /// `Option<Inner>` containing nested bytes.
    Option {
        carrier_ty: TokenStream2,
        inner: Box<CarrierShape>,
    },
    /// `Vec<Inner>` containing nested bytes.
    Vec {
        carrier_ty: TokenStream2,
        inner: Box<CarrierShape>,
    },
    /// `HashMap<K, Inner>` or `BTreeMap<K, Inner>` containing nested bytes.
    Map {
        carrier_ty: TokenStream2,
        map_path: syn::Path,
        val_shape: Box<CarrierShape>,
    },
    /// Tuple `(T0, T1, ...)` containing nested bytes.
    Tuple {
        carrier_ty: TokenStream2,
        elems: Vec<CarrierShape>,
    },
}

impl CarrierShape {
    fn is_identity(&self) -> bool {
        matches!(self, CarrierShape::Identity(_))
    }

    fn carrier_ty(&self) -> TokenStream2 {
        match self {
            CarrierShape::Identity(ty) => ty.clone(),
            CarrierShape::Bytes => quote! { ::caravan_rpc::codec::Bytes },
            CarrierShape::Option { carrier_ty, .. }
            | CarrierShape::Vec { carrier_ty, .. }
            | CarrierShape::Map { carrier_ty, .. }
            | CarrierShape::Tuple { carrier_ty, .. } => carrier_ty.clone(),
        }
    }

    /// Convert a reference expression `expr` (of type `&T`) into a `Serialize`-able
    /// wire representation where every nested `Vec<u8>` is wrapped in `ByteSliceRef`.
    fn to_wire_ref_expr(&self, expr: TokenStream2, depth: usize) -> TokenStream2 {
        match self {
            CarrierShape::Identity(_) => expr,
            CarrierShape::Bytes => quote! {
                ::caravan_rpc::codec::ByteSliceRef((#expr).as_slice())
            },
            CarrierShape::Option { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.to_wire_ref_expr(quote! { #v }, depth + 1);
                quote! { (#expr).as_ref().map(|#v| #inner_expr) }
            }
            CarrierShape::Vec { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.to_wire_ref_expr(quote! { #v }, depth + 1);
                quote! {
                    (#expr).iter().map(|#v| #inner_expr).collect::<::std::vec::Vec<_>>()
                }
            }
            CarrierShape::Map {
                map_path,
                val_shape,
                ..
            } => {
                let k = format_ident!("__caravan_k{}", depth);
                let v = format_ident!("__caravan_v{}", depth);
                let val_expr = val_shape.to_wire_ref_expr(quote! { #v }, depth + 1);
                quote! {
                    (#expr).iter().map(|(#k, #v)| (#k, #val_expr)).collect::<#map_path<_, _>>()
                }
            }
            CarrierShape::Tuple { elems, .. } => {
                let mut pats = Vec::with_capacity(elems.len());
                let mut out_elems = Vec::with_capacity(elems.len());
                for (i, shape) in elems.iter().enumerate() {
                    let var = format_ident!("__caravan_t{}_{}", depth, i);
                    let elem_expr = shape.to_wire_ref_expr(quote! { #var }, depth + 1);
                    pats.push(var);
                    out_elems.push(elem_expr);
                }
                quote! {
                    {
                        let (#(#pats,)*) = #expr;
                        (#(#out_elems,)*)
                    }
                }
            }
        }
    }

    /// Convert an owned carrier value `expr` (of type `self.carrier_ty()`) into
    /// the original Rust owned type `T`.
    fn from_carrier_expr(&self, expr: TokenStream2, depth: usize) -> TokenStream2 {
        match self {
            CarrierShape::Identity(_) => expr,
            CarrierShape::Bytes => quote! {
                ::caravan_rpc::codec::Bytes::into_vec(#expr)
            },
            CarrierShape::Option { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.from_carrier_expr(quote! { #v }, depth + 1);
                quote! { (#expr).map(|#v| #inner_expr) }
            }
            CarrierShape::Vec { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.from_carrier_expr(quote! { #v }, depth + 1);
                quote! {
                    (#expr).into_iter().map(|#v| #inner_expr).collect::<::std::vec::Vec<_>>()
                }
            }
            CarrierShape::Map {
                map_path,
                val_shape,
                ..
            } => {
                let k = format_ident!("__caravan_k{}", depth);
                let v = format_ident!("__caravan_v{}", depth);
                let val_expr = val_shape.from_carrier_expr(quote! { #v }, depth + 1);
                quote! {
                    (#expr).into_iter().map(|(#k, #v)| (#k, #val_expr)).collect::<#map_path<_, _>>()
                }
            }
            CarrierShape::Tuple { elems, .. } => {
                let mut pats = Vec::with_capacity(elems.len());
                let mut out_elems = Vec::with_capacity(elems.len());
                for (i, shape) in elems.iter().enumerate() {
                    let var = format_ident!("__caravan_t{}_{}", depth, i);
                    let elem_expr = shape.from_carrier_expr(quote! { #var }, depth + 1);
                    pats.push(var);
                    out_elems.push(elem_expr);
                }
                quote! {
                    {
                        let (#(#pats,)*) = #expr;
                        (#(#out_elems,)*)
                    }
                }
            }
        }
    }
}

enum ParamWire {
    /// Owned value or borrowed `&str` / `&[&str]` / `Option<&str>` whose wire
    /// representation is driven by `CarrierShape`.
    Owned(CarrierShape),
    /// Borrowed `&T` where `T` has a non-identity `CarrierShape`.
    RefToCarrier(CarrierShape),
    /// Borrowed `&[u8]`.
    ByteSlice,
    /// Borrowed `Option<&[u8]>`.
    OptionByteSlice,
    /// Borrowed `&[&[u8]]`.
    SliceOfByteSlices,
    /// Borrowed `&[Inner]` where `Inner` has a non-identity `CarrierShape`.
    SliceOfCarrier(CarrierShape),
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum BorrowKind {
    NotBorrowed,
    Str,
    Slice,
    OptionDeref,
    SliceOfStr,
    SliceOfByteSlices,
    Ref,
}

struct ParamSpec {
    ident: Ident,
    wire_name: String,
    orig_ty: Type,
    owned_ty: TokenStream2,
    call_expr: TokenStream2,
    extra_binding: Option<TokenStream2>,
    wire: ParamWire,
    borrow_kind: BorrowKind,
    default_expr: Option<Expr>,
}

impl ParamSpec {
    fn setter_ident(&self) -> Ident {
        if self.wire_name == "send" {
            // Wire parameter names must begin with a lowercase letter.
            format_ident!("_send")
        } else {
            self.ident.clone()
        }
    }
}

struct MethodSpec {
    ident: Ident,
    wire_name: String,
    ok_ty: Type,
    err_ty: Type,
    ok_carrier: CarrierShape,
    params: Vec<ParamSpec>,
    cleaned_fn: TraitItemFn,
}

/// Mark a trait as a Caravan RPC Wire 2 seam interface.
///
/// Supported forms:
/// - `#[wagon]` — enforces the Wire 2 contract and generates client/server
///   adapters plus `WagonMetadata { local_only: false }`.
/// - `#[wagon(local)]` (and deprecated alias `#[wagon(identity)]`) — emits the
///   trait unchanged and registers `WagonMetadata { local_only: true }`.
///
/// A call builder's optional setters use the parameter names. For an optional
/// parameter named `send`, use `._send(value)` and dispatch with `.send()`.
#[proc_macro_attribute]
pub fn wagon(attrs: TokenStream, item: TokenStream) -> TokenStream {
    let attrs2: TokenStream2 = attrs.into();
    let attr_str = attrs2.to_string();
    let trimmed = attr_str.trim();

    let parsed = parse_macro_input!(item as ItemTrait);

    if trimmed == "local" || trimmed == "identity" {
        return match expand_local_trait(&parsed) {
            Ok(ts) => ts.into(),
            Err(e) => e.to_compile_error().into(),
        };
    }

    if !trimmed.is_empty() {
        return syn::Error::new_spanned(
            attrs2,
            "unsupported #[wagon] argument; expected #[wagon] or #[wagon(local)]",
        )
        .to_compile_error()
        .into();
    }

    match expand_wire_trait(&parsed) {
        Ok(ts) => ts.into(),
        Err(e) => e.to_compile_error().into(),
    }
}

fn expand_local_trait(item: &ItemTrait) -> syn::Result<TokenStream2> {
    let interface_str = unraw_ident_string(&item.ident);
    Ok(quote! {
        #item

        ::caravan_rpc::__macro_support::inventory::submit! {
            ::caravan_rpc::WagonMetadata {
                interface_name: #interface_str,
                local_only: true,
            }
        }
    })
}

fn expand_wire_trait(item: &ItemTrait) -> syn::Result<TokenStream2> {
    let trait_ident = &item.ident;
    let vis = &item.vis;
    let interface_str = unraw_ident_string(trait_ident);

    if !is_interface_identifier(&interface_str) {
        return Err(syn::Error::new_spanned(
            trait_ident,
            "#[wagon] trait name must match ^[A-Z][A-Za-z0-9]*$",
        ));
    }

    if !item.generics.params.is_empty() {
        return Err(syn::Error::new_spanned(
            &item.generics,
            "#[wagon] traits cannot have generic or lifetime parameters; mark local-only traits with #[wagon(local)]",
        ));
    }

    let has_async_trait_attr = item.attrs.iter().any(|a| {
        a.path()
            .segments
            .last()
            .is_some_and(|seg| seg.ident == "async_trait")
    });

    let mut any_async = false;
    let mut any_sync = false;
    let mut first_async_span: Option<Span> = None;
    let mut first_sync_span: Option<Span> = None;

    for trait_item in &item.items {
        match trait_item {
            TraitItem::Fn(m) => {
                for lt in m.sig.generics.lifetimes() {
                    if lt.lifetime.ident == "async_trait" {
                        return Err(syn::Error::new_spanned(
                            &m.sig,
                            "place #[wagon] above #[async_trait]",
                        ));
                    }
                }
                if m.sig.asyncness.is_some() {
                    any_async = true;
                    first_async_span.get_or_insert_with(|| m.sig.span());
                } else {
                    any_sync = true;
                    first_sync_span.get_or_insert_with(|| m.sig.span());
                }
            }
            TraitItem::Type(t) => {
                return Err(syn::Error::new_spanned(
                    t,
                    "#[wagon] traits cannot declare associated types; mark local-only traits with #[wagon(local)]",
                ));
            }
            TraitItem::Const(c) => {
                return Err(syn::Error::new_spanned(
                    c,
                    "#[wagon] traits cannot declare associated constants; mark local-only traits with #[wagon(local)]",
                ));
            }
            other => {
                return Err(syn::Error::new_spanned(
                    other,
                    "unsupported item in #[wagon] trait",
                ));
            }
        }
    }

    let mode = if any_async && any_sync {
        return Err(syn::Error::new(
            first_async_span.unwrap_or_else(|| item.ident.span()),
            "all methods in a #[wagon] trait must be uniformly sync or uniformly async; mixing sync and async methods is not supported",
        ));
    } else if any_async {
        TraitMode::Async
    } else if has_async_trait_attr && any_sync {
        return Err(syn::Error::new(
            first_sync_span.unwrap_or_else(|| item.ident.span()),
            "#[async_trait] #[wagon] traits require every method to be async fn",
        ));
    } else {
        TraitMode::Sync
    };

    let mut methods = Vec::new();
    let mut cleaned_trait = item.clone();
    cleaned_trait.items.clear();

    for trait_item in &item.items {
        if let TraitItem::Fn(m) = trait_item {
            let spec = parse_method(m)?;
            cleaned_trait.items.push(TraitItem::Fn(spec.cleaned_fn.clone()));
            methods.push(spec);
        }
    }

    let extra_async_trait_on_trait = if mode == TraitMode::Async && !has_async_trait_attr {
        quote! { #[::caravan_rpc::__macro_support::async_trait::async_trait] }
    } else {
        quote! {}
    };

    let async_trait_on_impl = match mode {
        TraitMode::Sync => quote! {},
        TraitMode::Async => quote! { #[::caravan_rpc::__macro_support::async_trait::async_trait] },
    };

    let client_struct = format_ident!("{}HttpClient", interface_str);
    let snake_name = to_snake_case(&interface_str);

    // Unconditional compile-time type-bound checks (active even under --no-default-features).
    let mut bound_checks = Vec::new();
    for m in &methods {
        let ok_ty = &m.ok_ty;
        let err_ty = &m.err_ty;
        bound_checks.push(quote! {
            __assert_wagon_error::<#err_ty>();
            __assert_wagon_value::<#ok_ty>();
        });
        for p in &m.params {
            let owned_ty = &p.owned_ty;
            bound_checks.push(quote! {
                __assert_wagon_value::<#owned_ty>();
            });
        }
    }

    // Client builders + impl methods.
    let mut call_builder_defs = Vec::new();
    let mut call_builder_constructors = Vec::new();
    let mut client_methods = Vec::new();

    let mut proxy_methods = Vec::new();
    let wire_mod = format_ident!("__caravan_{}_wire_client", snake_name);
    for m in &methods {
        let (builder_def, builder_ctor) =
            emit_call_builder(&wire_mod, &client_struct, vis, m, &interface_str, mode);
        call_builder_defs.push(builder_def);
        call_builder_constructors.push(builder_ctor);
        client_methods.push(emit_client_trait_method(m, mode)?);
        proxy_methods.push(emit_proxy_method(trait_ident, m, mode)?);
    }
    let proxy_struct = format_ident!("__Caravan{}Client", interface_str);
    let live_router_fn = format_ident!("__caravan_{}_rpc_router", snake_name);
    let wire_client_mod = emit_wire_client_mod(&wire_mod, &client_struct, &methods, mode);

    // Server handlers + router registration.
    let mut handler_bindings = Vec::new();
    let mut router_chain = Vec::new();
    for m in &methods {
        let handler_ident = format_ident!("__caravan_handler_{}", m.wire_name);
        handler_bindings.push(emit_server_handler(trait_ident, m, &handler_ident, mode));
        let method_str = &m.wire_name;
        router_chain.push(quote! { .add_method(#method_str, #handler_ident) });
    }

    Ok(quote! {
        #extra_async_trait_on_trait
        #cleaned_trait

        ::caravan_rpc::__macro_support::inventory::submit! {
            ::caravan_rpc::WagonMetadata {
                interface_name: #interface_str,
                local_only: false,
            }
        }

        const _: () = {
            fn __assert_wagon_error<
                __E: ::std::convert::From<::caravan_rpc::RpcError> + ::std::fmt::Display,
            >() {}
            fn __assert_wagon_value<
                __T: ::caravan_rpc::__macro_support::serde::Serialize
                    + ::caravan_rpc::__macro_support::serde::de::DeserializeOwned,
            >() {}
            #[allow(dead_code)]
            fn __caravan_wagon_contract_checks() {
                #(#bound_checks)*
            }
        };

        // The client `client::<dyn Trait>()` returns: it chooses its target
        // (the provider registered now, or the remote callee) at each call.
        const _: () = {
            #[doc(hidden)]
            struct #proxy_struct(::caravan_rpc::__macro_support::ClientRoute);

            #async_trait_on_impl
            impl #trait_ident for #proxy_struct {
                #(#proxy_methods)*
            }

            ::caravan_rpc::__macro_support::inventory::submit! {
                ::caravan_rpc::WagonClientFactory {
                    interface_name: #interface_str,
                    type_id_fn: || ::std::any::TypeId::of::<dyn #trait_ident>(),
                    construct: |__route: ::caravan_rpc::__macro_support::ClientRoute|
                        -> ::std::boxed::Box<dyn ::std::any::Any + ::std::marker::Send + ::std::marker::Sync> {
                        let __client: ::std::sync::Arc<dyn #trait_ident> =
                            ::std::sync::Arc::new(#proxy_struct(__route));
                        ::std::boxed::Box::new(__client)
                    },
                }
            }
        };

        ::caravan_rpc::__macro_support::if_client! {
            // Only the wire client's storage lives in a module of its own, so
            // that its transport is private to that module. Everything that
            // names the trait or a type the user wrote stays here, in the
            // declaring scope, exactly as written.
            #wire_client_mod

            #[allow(unused_imports)]
            #vis use #wire_mod::#client_struct;

            #(#call_builder_defs)*

            #[allow(dead_code)]
            impl #wire_mod::#client_struct {
                #(#call_builder_constructors)*
            }

            #async_trait_on_impl
            impl #trait_ident for #wire_mod::#client_struct {
                #(#client_methods)*
            }

            ::caravan_rpc::__macro_support::inventory::submit! {
                ::caravan_rpc::HttpAdapterFactory {
                    interface_name: #interface_str,
                    type_id_fn: || ::std::any::TypeId::of::<dyn #trait_ident>(),
                    client_type_id_fn: || ::std::any::TypeId::of::<#wire_mod::#client_struct>(),
                    construct: |__remote: ::caravan_rpc::__macro_support::Remote|
                        -> ::std::boxed::Box<dyn ::std::any::Any + ::std::marker::Send + ::std::marker::Sync> {
                        let __adapter: ::std::sync::Arc<dyn #trait_ident> = ::std::sync::Arc::new(
                            #wire_mod::over(__remote),
                        );
                        ::std::boxed::Box::new(__adapter)
                    },
                    construct_client: #wire_mod::construct_client,
                }
            }
        }

        ::caravan_rpc::__macro_support::if_server! {
            const _: () = {
                // The routes the one serving path builds after the serving
                // checks: each call goes to the provider registered then.
                fn #live_router_fn(
                    __sealed: ::caravan_rpc::__macro_support::Sealed,
                ) -> ::caravan_rpc::server::RpcRouter {
                    #(#handler_bindings)*
                    ::caravan_rpc::server::RpcRouter::new(__sealed, #interface_str)
                        #(#router_chain)*
                }

                ::caravan_rpc::__macro_support::inventory::submit! {
                    ::caravan_rpc::HttpServerFactory {
                        interface_name: #interface_str,
                        build_router: #live_router_fn,
                    }
                }
            };
        }
    })
}

/// The wire client's own module. It holds the storage only, and names nothing
/// the user wrote: every path in it starts with `::caravan_rpc` or `::std`.
///
/// * the client struct, whose `remote` field is private to this module;
/// * `pub(super)` `over`, which builds the client around a `Remote` (only the
///   SDK makes one) for the factories in the declaring scope;
/// * a `pub(super)` `Method` enum of the trait's declared wire method names,
///   and the `pub(super)` dispatch, which takes one of them, never a free
///   string, and calls the bound `Remote`;
/// * `construct_client`, the factory of the client itself.
fn emit_wire_client_mod(
    wire_mod: &Ident,
    client_struct: &Ident,
    methods: &[MethodSpec],
    mode: TraitMode,
) -> TokenStream2 {
    // The variants are the wire names, made here at the call site: never the
    // user's tokens.
    let variants: Vec<Ident> = methods
        .iter()
        .map(|m| Ident::new_raw(&m.wire_name, Span::call_site()))
        .collect();
    let wire_names: Vec<&str> = methods.iter().map(|m| m.wire_name.as_str()).collect();
    let raw_value = quote! { ::caravan_rpc::__macro_support::serde_json::value::RawValue };
    let args_map = quote! {
        ::caravan_rpc::__macro_support::serde_json::Map<
            ::std::string::String,
            ::caravan_rpc::__macro_support::serde_json::Value,
        >
    };
    let dispatch = match mode {
        TraitMode::Sync => quote! {
            /// Send one call of `method` to the bound interface and wait for
            /// its result.
            pub(super) fn __caravan_dispatch_sync(
                &self,
                method: Method,
                args: &#args_map,
            ) -> ::std::result::Result<::std::boxed::Box<#raw_value>, ::caravan_rpc::RpcError> {
                self.remote.dispatch_sync(method.wire_name(), args)
            }
        },
        TraitMode::Async => quote! {
            /// Send one call of `method` to the bound interface.
            pub(super) async fn __caravan_dispatch_async(
                &self,
                method: Method,
                args: &#args_map,
            ) -> ::std::result::Result<::std::boxed::Box<#raw_value>, ::caravan_rpc::RpcError> {
                self.remote.dispatch_async(method.wire_name(), args).await
            }
        },
    };
    quote! {
        #[doc(hidden)]
        mod #wire_mod {
            /// This trait's wire client: call builders that leave an optional
            /// argument off the wire when it is not set. Get one, after the
            /// caller checks, from `caravan_rpc::client_with`.
            pub struct #client_struct {
                remote: ::caravan_rpc::__macro_support::Remote,
            }

            /// The trait's own methods, by their wire names: the only calls
            /// the dispatch sends.
            #[allow(non_camel_case_types, dead_code)]
            #[derive(Clone, Copy)]
            pub(super) enum Method {
                #(#variants,)*
            }

            impl Method {
                fn wire_name(self) -> &'static str {
                    match self {
                        #(Method::#variants => #wire_names,)*
                    }
                }
            }

            impl #client_struct {
                #dispatch
            }

            /// The client over a transport only the SDK makes, bound to this
            /// trait's interface after the caller checks.
            pub(super) fn over(remote: ::caravan_rpc::__macro_support::Remote) -> #client_struct {
                #client_struct { remote }
            }

            /// The wire client as an `Arc<Client>`, for its call builders.
            pub(super) fn construct_client(
                remote: ::caravan_rpc::__macro_support::Remote,
            ) -> ::std::boxed::Box<dyn ::std::any::Any + ::std::marker::Send + ::std::marker::Sync> {
                ::std::boxed::Box::new(::std::sync::Arc::new(#client_struct { remote }))
            }
        }
    }
}

fn parse_method(m: &TraitItemFn) -> syn::Result<MethodSpec> {
    let method_ident = m.sig.ident.clone();
    let method_name = unraw_ident_string(&method_ident);
    if !is_wire_identifier(&method_name) {
        return Err(syn::Error::new_spanned(
            &m.sig.ident,
            "#[wagon] method name must match ^[a-z][a-z0-9_]*$",
        ));
    }

    if m.sig.generics.type_params().next().is_some()
        || m.sig.generics.const_params().next().is_some()
    {
        return Err(syn::Error::new_spanned(
            &m.sig.generics,
            "#[wagon] methods cannot have generic type or const parameters",
        ));
    }

    // Validate receiver: must be `&self` (immutable shared reference).
    match m.sig.inputs.first() {
        Some(FnArg::Receiver(rec)) => {
            if rec.reference.is_none() || rec.mutability.is_some() {
                return Err(syn::Error::new_spanned(
                    rec,
                    "#[wagon] methods must take `&self` (not `self` or `&mut self`)",
                ));
            }
        }
        _ => {
            return Err(syn::Error::new_spanned(
                &m.sig,
                "#[wagon] methods must take `&self` as their first parameter",
            ));
        }
    }

    // Parse return type: must be `Result<T, E>` with owned `T` and `E`.
    let (ok_ty, err_ty) = parse_result_return_type(&m.sig)?;
    if contains_reference_or_lifetime(&ok_ty) {
        return Err(syn::Error::new_spanned(
            &ok_ty,
            "#[wagon] method return type cannot borrow data",
        ));
    }
    if contains_reference_or_lifetime(&err_ty) {
        return Err(syn::Error::new_spanned(
            &err_ty,
            "#[wagon] method error type cannot borrow data",
        ));
    }
    let ok_carrier = analyze_owned_carrier(&ok_ty);

    // Parse parameters and strip `#[default = <expr>]` from the emitted trait signature.
    let mut cleaned_fn = m.clone();
    let mut params = Vec::new();
    for input in cleaned_fn.sig.inputs.iter_mut().skip(1) {
        let FnArg::Typed(pat_type) = input else {
            return Err(syn::Error::new_spanned(
                input,
                "unexpected receiver parameter",
            ));
        };

        let default_expr = extract_default_attr(&mut pat_type.attrs)?;
        let param_ident = match &*pat_type.pat {
            Pat::Ident(pi) if pi.subpat.is_none() => pi.ident.clone(),
            other => {
                return Err(syn::Error::new_spanned(
                    other,
                    "#[wagon] method parameters must be simple identifiers",
                ));
            }
        };
        let wire_name = unraw_ident_string(&param_ident);
        if !is_wire_identifier(&wire_name) {
            return Err(syn::Error::new_spanned(
                &param_ident,
                "#[wagon] parameter name must match ^[a-z][a-z0-9_]*$",
            ));
        }

        let (owned_ty, call_expr, extra_binding, wire, borrow_kind) =
            lower_param_type(&pat_type.ty, &param_ident, &wire_name)?;

        params.push(ParamSpec {
            ident: param_ident,
            wire_name,
            orig_ty: (*pat_type.ty).clone(),
            owned_ty,
            call_expr,
            extra_binding,
            wire,
            borrow_kind,
            default_expr,
        });
    }

    Ok(MethodSpec {
        ident: method_ident,
        wire_name: method_name,
        ok_ty,
        err_ty,
        ok_carrier,
        params,
        cleaned_fn,
    })
}

fn extract_default_attr(attrs: &mut Vec<Attribute>) -> syn::Result<Option<Expr>> {
    let mut default_expr: Option<Expr> = None;
    let mut kept = Vec::with_capacity(attrs.len());
    for attr in attrs.drain(..) {
        if attr.path().is_ident("default") {
            if default_expr.is_some() {
                return Err(syn::Error::new_spanned(
                    attr,
                    "duplicate #[default = ...] attribute on parameter",
                ));
            }
            match attr.meta {
                Meta::NameValue(nv) => {
                    default_expr = Some(nv.value);
                }
                other => {
                    return Err(syn::Error::new_spanned(
                        other,
                        "expected #[default = <expr>] attribute",
                    ));
                }
            }
        } else {
            kept.push(attr);
        }
    }
    *attrs = kept;
    Ok(default_expr)
}

fn parse_result_return_type(sig: &syn::Signature) -> syn::Result<(Type, Type)> {
    let ReturnType::Type(_, ty) = &sig.output else {
        return Err(syn::Error::new_spanned(
            sig,
            "#[wagon] methods must return Result<T, E> where E: From<caravan_rpc::RpcError> + Display (or mark the trait #[wagon(local)])",
        ));
    };

    if let Type::Path(tp) = ty.as_ref()
        && tp.qself.is_none()
        && let Some(last) = tp.path.segments.last()
        && last.ident == "Result"
        && let PathArguments::AngleBracketed(args) = &last.arguments
    {
        let mut type_args = args.args.iter().filter_map(|a| match a {
            GenericArgument::Type(t) => Some(t.clone()),
            _ => None,
        });
        if let (Some(ok_ty), Some(err_ty), None) =
            (type_args.next(), type_args.next(), type_args.next())
        {
            return Ok((ok_ty, err_ty));
        }
    }

    Err(syn::Error::new_spanned(
        ty,
        "#[wagon] methods must return Result<T, E> with explicit Ok and Err types where E: From<caravan_rpc::RpcError> + Display (or mark the trait #[wagon(local)])",
    ))
}

fn lower_param_type(
    ty: &Type,
    ident: &Ident,
    wire_name: &str,
) -> syn::Result<(
    TokenStream2,
    TokenStream2,
    Option<TokenStream2>,
    ParamWire,
    BorrowKind,
)> {
    // Supported borrowed Option<&str> and Option<&[u8]>.
    if let Some(opt_inner) = unwrap_option_type(ty)
        && let Type::Reference(r) = opt_inner
        && r.mutability.is_none()
    {
        if is_str_path(&r.elem) {
            return Ok((
                quote! { ::std::option::Option<::std::string::String> },
                quote! { #ident.as_deref() },
                None,
                ParamWire::Owned(CarrierShape::Identity(
                    quote! { ::std::option::Option<::std::string::String> },
                )),
                BorrowKind::OptionDeref,
            ));
        }
        if let Type::Slice(slice) = &*r.elem
            && is_u8_path(&slice.elem)
        {
            return Ok((
                quote! { ::std::option::Option<::std::vec::Vec<u8>> },
                quote! { #ident.as_deref() },
                None,
                ParamWire::OptionByteSlice,
                BorrowKind::OptionDeref,
            ));
        }
    }

    if let Type::Reference(r) = ty {
        if r.mutability.is_some() {
            return Err(syn::Error::new_spanned(
                ty,
                "#[wagon] parameters cannot be mutable references (&mut T)",
            ));
        }
        let inner = &*r.elem;
        if is_str_path(inner) {
            return Ok((
                quote! { ::std::string::String },
                quote! { #ident.as_str() },
                None,
                ParamWire::Owned(CarrierShape::Identity(quote! { ::std::string::String })),
                BorrowKind::Str,
            ));
        }
        if let Type::Slice(slice) = inner {
            if is_u8_path(&slice.elem) {
                return Ok((
                    quote! { ::std::vec::Vec<u8> },
                    quote! { #ident.as_slice() },
                    None,
                    ParamWire::ByteSlice,
                    BorrowKind::Slice,
                ));
            }
            if let Type::Reference(inner_ref) = &*slice.elem
                && inner_ref.mutability.is_none()
            {
                if is_str_path(&inner_ref.elem) {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", wire_name);
                    return Ok((
                        quote! { ::std::vec::Vec<::std::string::String> },
                        quote! { &#borrowed_ident },
                        Some(quote! {
                            let #borrowed_ident: ::std::vec::Vec<&str> =
                                #ident.iter().map(::std::string::String::as_str).collect();
                        }),
                        ParamWire::Owned(CarrierShape::Identity(
                            quote! { ::std::vec::Vec<::std::string::String> },
                        )),
                        BorrowKind::SliceOfStr,
                    ));
                }
                if let Type::Slice(inner_slice) = &*inner_ref.elem
                    && is_u8_path(&inner_slice.elem)
                {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", wire_name);
                    return Ok((
                        quote! { ::std::vec::Vec<::std::vec::Vec<u8>> },
                        quote! { &#borrowed_ident },
                        Some(quote! {
                            let #borrowed_ident: ::std::vec::Vec<&[u8]> =
                                #ident.iter().map(::std::vec::Vec::as_slice).collect();
                        }),
                        ParamWire::SliceOfByteSlices,
                        BorrowKind::SliceOfByteSlices,
                    ));
                }
            }
            let elem_ty = &slice.elem;
            if !contains_reference_or_lifetime(elem_ty) {
                let elem_shape = analyze_owned_carrier(elem_ty);
                let wire = if elem_shape.is_identity() {
                    ParamWire::Owned(CarrierShape::Identity(quote! { ::std::vec::Vec<#elem_ty> }))
                } else {
                    ParamWire::SliceOfCarrier(elem_shape)
                };
                return Ok((
                    quote! { ::std::vec::Vec<#elem_ty> },
                    quote! { #ident.as_slice() },
                    None,
                    wire,
                    BorrowKind::Slice,
                ));
            }
            return Err(syn::Error::new_spanned(
                ty,
                "unsupported borrowed slice parameter type in #[wagon] trait",
            ));
        }
        // `&T` where `T` is a sized owned type (e.g. `&serde_json::Value`).
        if !contains_reference_or_lifetime(inner) && !is_unsized_shape(inner) {
            let shape = analyze_owned_carrier(inner);
            let wire = if shape.is_identity() {
                ParamWire::Owned(shape)
            } else {
                ParamWire::RefToCarrier(shape)
            };
            return Ok((
                quote! { #inner },
                quote! { &#ident },
                None,
                wire,
                BorrowKind::Ref,
            ));
        }
        return Err(syn::Error::new_spanned(
            ty,
            "unsupported borrowed parameter type in #[wagon] trait",
        ));
    }

    if contains_reference_or_lifetime(ty) || is_unsized_shape(ty) {
        return Err(syn::Error::new_spanned(
            ty,
            "#[wagon] parameter type cannot contain references or lifetimes",
        ));
    }

    let shape = analyze_owned_carrier(ty);
    Ok((
        quote! { #ty },
        quote! { #ident },
        None,
        ParamWire::Owned(shape),
        BorrowKind::NotBorrowed,
    ))
}

fn elide_lifetimes(ty: &Type) -> Type {
    let mut cloned = ty.clone();
    match &mut cloned {
        Type::Reference(r) => {
            r.lifetime = None;
            *r.elem = elide_lifetimes(&r.elem);
        }
        Type::Slice(s) => {
            *s.elem = elide_lifetimes(&s.elem);
        }
        Type::Array(a) => {
            *a.elem = elide_lifetimes(&a.elem);
        }
        Type::Tuple(t) => {
            for elem in &mut t.elems {
                *elem = elide_lifetimes(elem);
            }
        }
        Type::Paren(p) => {
            *p.elem = elide_lifetimes(&p.elem);
        }
        Type::Group(g) => {
            *g.elem = elide_lifetimes(&g.elem);
        }
        Type::Path(p) => {
            for seg in &mut p.path.segments {
                if let PathArguments::AngleBracketed(args) = &mut seg.arguments {
                    for arg in &mut args.args {
                        match arg {
                            GenericArgument::Lifetime(lt) => {
                                *lt = syn::Lifetime::new("'_", Span::call_site());
                            }
                            GenericArgument::Type(inner) => {
                                *inner = elide_lifetimes(inner);
                            }
                            _ => {}
                        }
                    }
                }
            }
        }
        _ => {}
    }
    cloned
}

fn analyze_owned_carrier(ty: &Type) -> CarrierShape {
    match ty {
        Type::Paren(p) => return analyze_owned_carrier(&p.elem),
        Type::Group(g) => return analyze_owned_carrier(&g.elem),
        Type::Tuple(t) => {
            let shapes: Vec<CarrierShape> = t.elems.iter().map(analyze_owned_carrier).collect();
            if shapes.iter().all(CarrierShape::is_identity) {
                return CarrierShape::Identity(quote! { #ty });
            }
            let carrier_elems: Vec<TokenStream2> = shapes.iter().map(CarrierShape::carrier_ty).collect();
            return CarrierShape::Tuple {
                carrier_ty: quote! { (#(#carrier_elems,)*) },
                elems: shapes,
            };
        }
        _ => {}
    }

    if is_vec_u8(ty) {
        return CarrierShape::Bytes;
    }

    if let Some(inner_ty) = unwrap_option_type(ty) {
        let inner = analyze_owned_carrier(inner_ty);
        if !inner.is_identity() {
            let inner_carrier = inner.carrier_ty();
            return CarrierShape::Option {
                carrier_ty: quote! { ::std::option::Option<#inner_carrier> },
                inner: Box::new(inner),
            };
        }
        return CarrierShape::Identity(quote! { #ty });
    }

    if let Some(elem_ty) = unwrap_vec_type(ty) {
        let inner = analyze_owned_carrier(elem_ty);
        if !inner.is_identity() {
            let inner_carrier = inner.carrier_ty();
            return CarrierShape::Vec {
                carrier_ty: quote! { ::std::vec::Vec<#inner_carrier> },
                inner: Box::new(inner),
            };
        }
        return CarrierShape::Identity(quote! { #ty });
    }

    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
        && (last.ident == "HashMap" || last.ident == "BTreeMap")
        && let PathArguments::AngleBracketed(args) = &last.arguments
    {
        let mut type_args = args.args.iter().filter_map(|a| match a {
            GenericArgument::Type(t) => Some(t),
            _ => None,
        });
        if let (Some(key_ty), Some(val_ty), None) =
            (type_args.next(), type_args.next(), type_args.next())
        {
            let val_shape = analyze_owned_carrier(val_ty);
            if !val_shape.is_identity() {
                let mut map_path = p.path.clone();
                if let Some(seg) = map_path.segments.last_mut() {
                    seg.arguments = PathArguments::None;
                }
                let val_carrier = val_shape.carrier_ty();
                return CarrierShape::Map {
                    carrier_ty: quote! { #map_path<#key_ty, #val_carrier> },
                    map_path,
                    val_shape: Box::new(val_shape),
                };
            }
        }
    }

    CarrierShape::Identity(quote! { #ty })
}

fn unwrap_vec_type(ty: &Type) -> Option<&Type> {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
        && last.ident == "Vec"
        && let PathArguments::AngleBracketed(args) = &last.arguments
        && args.args.len() == 1
        && let Some(GenericArgument::Type(elem)) = args.args.first()
    {
        return Some(elem);
    }
    None
}

fn is_str_path(ty: &Type) -> bool {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
    {
        return last.ident == "str";
    }
    false
}

fn is_u8_path(ty: &Type) -> bool {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && p.path.segments.len() == 1
        && let Some(seg) = p.path.segments.first()
    {
        return seg.ident == "u8" && matches!(seg.arguments, PathArguments::None);
    }
    false
}

fn is_vec_u8(ty: &Type) -> bool {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
        && last.ident == "Vec"
        && let PathArguments::AngleBracketed(args) = &last.arguments
        && args.args.len() == 1
        && let Some(GenericArgument::Type(elem)) = args.args.first()
    {
        return is_u8_path(elem);
    }
    false
}

fn unwrap_option_type(ty: &Type) -> Option<&Type> {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
        && last.ident == "Option"
        && let PathArguments::AngleBracketed(args) = &last.arguments
        && args.args.len() == 1
        && let Some(GenericArgument::Type(inner)) = args.args.first()
    {
        return Some(inner);
    }
    None
}

fn is_unsized_shape(ty: &Type) -> bool {
    matches!(
        ty,
        Type::Slice(_)
            | Type::TraitObject(_)
            | Type::ImplTrait(_)
            | Type::BareFn(_)
            | Type::Ptr(_)
            | Type::Never(_)
    )
}

fn contains_reference_or_lifetime(ty: &Type) -> bool {
    match ty {
        Type::Reference(_)
        | Type::Slice(_)
        | Type::TraitObject(_)
        | Type::ImplTrait(_)
        | Type::BareFn(_)
        | Type::Ptr(_) => true,
        Type::Array(arr) => contains_reference_or_lifetime(&arr.elem),
        Type::Tuple(t) => t.elems.iter().any(contains_reference_or_lifetime),
        Type::Path(path) => {
            for segment in &path.path.segments {
                if let PathArguments::AngleBracketed(args) = &segment.arguments {
                    for arg in &args.args {
                        match arg {
                            GenericArgument::Lifetime(_) => return true,
                            GenericArgument::Type(inner)
                                if contains_reference_or_lifetime(inner) =>
                            {
                                return true;
                            }
                            _ => {}
                        }
                    }
                }
            }
            false
        }
        Type::Paren(p) => contains_reference_or_lifetime(&p.elem),
        Type::Group(g) => contains_reference_or_lifetime(&g.elem),
        _ => false,
    }
}

fn emit_param_encode_expr(ident: &Ident, wire: &ParamWire) -> TokenStream2 {
    match wire {
        ParamWire::ByteSlice => quote! {
            ::caravan_rpc::codec::to_wire_value(&::caravan_rpc::codec::ByteSliceRef(#ident))
        },
        ParamWire::OptionByteSlice => quote! {
            ::caravan_rpc::codec::to_wire_value(
                &#ident.map(::caravan_rpc::codec::ByteSliceRef),
            )
        },
        ParamWire::SliceOfByteSlices => quote! {
            ::caravan_rpc::codec::to_wire_value(
                &#ident
                    .iter()
                    .map(|__v| ::caravan_rpc::codec::ByteSliceRef(__v))
                    .collect::<::std::vec::Vec<_>>(),
            )
        },
        ParamWire::SliceOfCarrier(elem_shape) => {
            let elem_expr = elem_shape.to_wire_ref_expr(quote! { __caravan_elem }, 0);
            quote! {
                ::caravan_rpc::codec::to_wire_value(
                    &#ident
                        .iter()
                        .map(|__caravan_elem| #elem_expr)
                        .collect::<::std::vec::Vec<_>>(),
                )
            }
        }
        ParamWire::RefToCarrier(shape) => {
            let wire_expr = shape.to_wire_ref_expr(quote! { #ident }, 0);
            quote! {
                ::caravan_rpc::codec::to_wire_value(&(#wire_expr))
            }
        }
        ParamWire::Owned(shape) => {
            if shape.is_identity() {
                quote! { ::caravan_rpc::codec::to_wire_value(&#ident) }
            } else {
                let wire_expr = shape.to_wire_ref_expr(quote! { &#ident }, 0);
                quote! { ::caravan_rpc::codec::to_wire_value(&(#wire_expr)) }
            }
        }
    }
}

fn emit_carrier_decode_expr(shape: &CarrierShape, raw_expr: TokenStream2) -> TokenStream2 {
    let carrier_ty = shape.carrier_ty();
    if shape.is_identity() {
        quote! {
            ::caravan_rpc::codec::from_wire_str::<#carrier_ty>(#raw_expr)
        }
    } else {
        let conv = shape.from_carrier_expr(quote! { __caravan_c }, 0);
        quote! {
            ::caravan_rpc::codec::from_wire_str::<#carrier_ty>(#raw_expr)
                .map(|__caravan_c| #conv)
        }
    }
}

fn emit_param_decode_expr(
    owned_ty: &TokenStream2,
    wire: &ParamWire,
    raw_expr: TokenStream2,
) -> TokenStream2 {
    match wire {
        ParamWire::ByteSlice => quote! {
            ::caravan_rpc::codec::from_wire_str::<::caravan_rpc::codec::Bytes>(#raw_expr)
                .map(::caravan_rpc::codec::Bytes::into_vec)
        },
        ParamWire::OptionByteSlice => quote! {
            ::caravan_rpc::codec::from_wire_str::<::std::option::Option<::caravan_rpc::codec::Bytes>>(#raw_expr)
                .map(|__opt| __opt.map(::caravan_rpc::codec::Bytes::into_vec))
        },
        ParamWire::SliceOfByteSlices => quote! {
            ::caravan_rpc::codec::from_wire_str::<::std::vec::Vec<::caravan_rpc::codec::Bytes>>(#raw_expr)
                .map(|__v| __v.into_iter().map(::caravan_rpc::codec::Bytes::into_vec).collect::<::std::vec::Vec<_>>())
        },
        ParamWire::SliceOfCarrier(elem_shape) => {
            let elem_carrier = elem_shape.carrier_ty();
            let elem_conv = elem_shape.from_carrier_expr(quote! { __caravan_elem }, 0);
            quote! {
                ::caravan_rpc::codec::from_wire_str::<::std::vec::Vec<#elem_carrier>>(#raw_expr)
                    .map(|__v| __v.into_iter().map(|__caravan_elem| #elem_conv).collect::<::std::vec::Vec<_>>())
            }
        }
        ParamWire::RefToCarrier(shape) | ParamWire::Owned(shape) => {
            if shape.is_identity() {
                quote! { ::caravan_rpc::codec::from_wire_str::<#owned_ty>(#raw_expr) }
            } else {
                emit_carrier_decode_expr(shape, raw_expr)
            }
        }
    }
}

/// The call builder type of method `m`: `<Trait><Method>Call`.
fn call_builder_ident(interface_str: &str, m: &MethodSpec) -> Ident {
    format_ident!("{}{}Call", interface_str, to_pascal_case(&m.wire_name))
}

/// Method `m`'s call builder and its constructor, emitted in the declaring
/// scope: the builder names the user's types as written, and sends through the
/// wire client's `pub(super)` dispatch, naming the method by its `Method`
/// variant.
fn emit_call_builder(
    wire_mod: &Ident,
    client_struct: &Ident,
    vis: &syn::Visibility,
    m: &MethodSpec,
    interface_str: &str,
    mode: TraitMode,
) -> (TokenStream2, TokenStream2) {
    let builder_struct = call_builder_ident(interface_str, m);
    let call_fn = format_ident!("{}_call", m.wire_name);
    let method_variant = Ident::new_raw(&m.wire_name, Span::call_site());
    let ok_ty = &m.ok_ty;
    let err_ty = &m.err_ty;

    let mut req_sig_params = Vec::new();
    let mut req_inserts = Vec::new();
    let mut opt_setters = Vec::new();

    for p in &m.params {
        let p_ident = &p.ident;
        let p_wire = &p.wire_name;
        // Builders serialize inputs immediately. Only the client is borrowed
        // by the returned builder, so input lifetimes are local to each call.
        let p_ty = elide_lifetimes(&p.orig_ty);
        let enc_expr = emit_param_encode_expr(p_ident, &p.wire);
        let insert_stmt = quote! {
            if let ::std::result::Result::Ok(ref mut __map) = __args {
                match #enc_expr {
                    ::std::result::Result::Ok(__v) => {
                        __map.insert(::std::string::String::from(#p_wire), __v);
                    }
                    ::std::result::Result::Err(__e) => {
                        __args = ::std::result::Result::Err(::caravan_rpc::RpcError::Contract(
                            ::caravan_rpc::RpcContractError::new(
                                0,
                                ::caravan_rpc::codec::CODE_BAD_ARGUMENT,
                                __e.to_string(),
                            ),
                        ));
                    }
                }
            }
        };

        if p.default_expr.is_some() {
            let setter = p.setter_ident();
            opt_setters.push(quote! {
                #vis fn #setter(mut self, #p_ident: #p_ty) -> Self {
                    let mut __args = self.args;
                    #insert_stmt
                    self.args = __args;
                    self
                }
            });
        } else {
            req_sig_params.push(quote! { #p_ident: #p_ty });
            req_inserts.push(insert_stmt);
        }
    }

    let decode_res = emit_carrier_decode_expr(&m.ok_carrier, quote! { __raw.get() });

    let send_fn = match mode {
        TraitMode::Sync => quote! {
            #vis fn send(self) -> ::std::result::Result<#ok_ty, #err_ty> {
                let __args = match self.args {
                    ::std::result::Result::Ok(__m) => __m,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                let __raw = match self.client.__caravan_dispatch_sync(
                    #wire_mod::Method::#method_variant,
                    &__args,
                ) {
                    ::std::result::Result::Ok(__r) => __r,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                match #decode_res {
                    ::std::result::Result::Ok(__val) => ::std::result::Result::Ok(__val),
                    ::std::result::Result::Err(__e) => {
                        let __err = ::caravan_rpc::RpcError::Transport(
                            ::caravan_rpc::RpcTransportError::new(
                                200,
                                "",
                                format!("failed to decode result: {}", __e),
                            ),
                        );
                        ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__err))
                    }
                }
            }
        },
        TraitMode::Async => quote! {
            #vis async fn send(self) -> ::std::result::Result<#ok_ty, #err_ty> {
                let __args = match self.args {
                    ::std::result::Result::Ok(__m) => __m,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                let __raw = match self.client.__caravan_dispatch_async(
                    #wire_mod::Method::#method_variant,
                    &__args,
                ).await {
                    ::std::result::Result::Ok(__r) => __r,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                match #decode_res {
                    ::std::result::Result::Ok(__val) => ::std::result::Result::Ok(__val),
                    ::std::result::Result::Err(__e) => {
                        let __err = ::caravan_rpc::RpcError::Transport(
                            ::caravan_rpc::RpcTransportError::new(
                                200,
                                "",
                                format!("failed to decode result: {}", __e),
                            ),
                        );
                        ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__err))
                    }
                }
            }
        },
    };

    let builder_ctor = quote! {
        #vis fn #call_fn<'__caravan_a>(
            &'__caravan_a self
            #(, #req_sig_params)*
        ) -> #builder_struct<'__caravan_a> {
            let mut __args: ::std::result::Result<
                ::caravan_rpc::__macro_support::serde_json::Map<
                    ::std::string::String,
                    ::caravan_rpc::__macro_support::serde_json::Value,
                >,
                ::caravan_rpc::RpcError,
            > = ::std::result::Result::Ok(::caravan_rpc::__macro_support::serde_json::Map::new());
            #(#req_inserts)*
            #builder_struct {
                client: self,
                args: __args,
            }
        }
    };

    let builder_def = quote! {
        #[allow(dead_code)]
        #vis struct #builder_struct<'__caravan_a> {
            client: &'__caravan_a #wire_mod::#client_struct,
            args: ::std::result::Result<
                ::caravan_rpc::__macro_support::serde_json::Map<
                    ::std::string::String,
                    ::caravan_rpc::__macro_support::serde_json::Value,
                >,
                ::caravan_rpc::RpcError,
            >,
        }

        #[allow(dead_code)]
        impl<'__caravan_a> #builder_struct<'__caravan_a> {
            #(#opt_setters)*
            #send_fn
        }
    };

    (builder_def, builder_ctor)
}

fn emit_client_trait_method(m: &MethodSpec, mode: TraitMode) -> syn::Result<TokenStream2> {
    let call_fn = format_ident!("{}_call", m.wire_name);
    let mut req_args = Vec::new();
    let mut opt_chain = Vec::new();
    for p in &m.params {
        let p_ident = &p.ident;
        if p.default_expr.is_some() {
            let setter = p.setter_ident();
            opt_chain.push(quote! { .#setter(#p_ident) });
        } else {
            req_args.push(quote! { #p_ident });
        }
    }

    let send_expr = match mode {
        TraitMode::Sync => quote! {
            self.#call_fn(#(#req_args),*) #(#opt_chain)* .send()
        },
        TraitMode::Async => quote! {
            self.#call_fn(#(#req_args),*) #(#opt_chain)* .send().await
        },
    };

    let block: syn::Block = syn::parse2(quote! { { #send_expr } })?;
    let mut impl_fn = m.cleaned_fn.clone();
    impl_fn.default = Some(block);
    impl_fn.semi_token = None;
    Ok(quote! { #impl_fn })
}

fn emit_proxy_method(
    trait_ident: &Ident,
    m: &MethodSpec,
    mode: TraitMode,
) -> syn::Result<TokenStream2> {
    let method_ident = &m.ident;
    let err_ty = &m.err_ty;
    let args: Vec<&Ident> = m.params.iter().map(|p| &p.ident).collect();
    let call = match mode {
        TraitMode::Sync => quote! { <dyn #trait_ident>::#method_ident(&*__target #(, #args)*) },
        TraitMode::Async => {
            quote! { <dyn #trait_ident>::#method_ident(&*__target #(, #args)*).await }
        }
    };
    let block: syn::Block = syn::parse2(quote! {{
        let __target = match self.0.target::<dyn #trait_ident>() {
            ::std::result::Result::Ok(__t) => __t,
            ::std::result::Result::Err(__e) => {
                return ::std::result::Result::Err(
                    <#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e),
                );
            }
        };
        #call
    }})?;
    let mut impl_fn = m.cleaned_fn.clone();
    impl_fn.default = Some(block);
    impl_fn.semi_token = None;
    Ok(quote! { #impl_fn })
}

fn emit_server_handler(
    trait_ident: &Ident,
    m: &MethodSpec,
    handler_ident: &Ident,
    mode: TraitMode,
) -> TokenStream2 {
    let method_ident = &m.ident;
    let known_names: Vec<&str> = m.params.iter().map(|p| p.wire_name.as_str()).collect();

    let mut decode_blocks = Vec::new();
    let mut call_args = Vec::new();

    for p in &m.params {
        let p_ident = &p.ident;
        let p_wire = &p.wire_name;
        let owned_ty = &p.owned_ty;
        let decode_expr = emit_param_decode_expr(owned_ty, &p.wire, quote! { __raw.get() });

        if p.borrow_kind != BorrowKind::NotBorrowed
            && let Some(default_expr) = &p.default_expr
        {
            decode_blocks.push(quote! {
                let #p_ident: ::std::option::Option<#owned_ty> = match __args.remove(#p_wire) {
                    ::std::option::Option::Some(__raw) => match #decode_expr {
                        ::std::result::Result::Ok(__t) => ::std::option::Option::Some(__t),
                        ::std::result::Result::Err(::caravan_rpc::codec::CodecError::InvalidContract(__e)) => {
                            return ::caravan_rpc::server::HandlerOutcome::Internal(__e);
                        }
                        ::std::result::Result::Err(::caravan_rpc::codec::CodecError::InvalidValue(__e)) => {
                            return ::caravan_rpc::server::HandlerOutcome::BadArgument(
                                format!("argument {:?}: {}", #p_wire, __e),
                            );
                        }
                    },
                    ::std::option::Option::None => ::std::option::Option::None,
                };
            });

            let arg_ident = format_ident!("__caravan_arg_{}", p_wire);
            let elided_ty = elide_lifetimes(&p.orig_ty);
            let binding = match p.borrow_kind {
                BorrowKind::Str => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => __owned.as_str(),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::Slice => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => __owned.as_slice(),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::OptionDeref => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => __owned.as_deref(),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::SliceOfStr => {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", p_wire);
                    quote! {
                        let #borrowed_ident: ::std::vec::Vec<&str> = match &#p_ident {
                            ::std::option::Option::Some(__owned) => {
                                __owned.iter().map(::std::string::String::as_str).collect()
                            }
                            ::std::option::Option::None => ::std::vec::Vec::new(),
                        };
                        let #arg_ident: #elided_ty = match &#p_ident {
                            ::std::option::Option::Some(_) => #borrowed_ident.as_slice(),
                            ::std::option::Option::None => { #default_expr }
                        };
                    }
                }
                BorrowKind::SliceOfByteSlices => {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", p_wire);
                    quote! {
                        let #borrowed_ident: ::std::vec::Vec<&[u8]> = match &#p_ident {
                            ::std::option::Option::Some(__owned) => {
                                __owned.iter().map(::std::vec::Vec::as_slice).collect()
                            }
                            ::std::option::Option::None => ::std::vec::Vec::new(),
                        };
                        let #arg_ident: #elided_ty = match &#p_ident {
                            ::std::option::Option::Some(_) => #borrowed_ident.as_slice(),
                            ::std::option::Option::None => { #default_expr }
                        };
                    }
                }
                BorrowKind::Ref => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => __owned,
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::NotBorrowed => unreachable!(),
            };
            call_args.push((quote! { #arg_ident }, binding));
            continue;
        }

        let extra = p.extra_binding.clone().unwrap_or_default();
        let missing_arm = match &p.default_expr {
            Some(expr) => quote! { #expr },
            None => quote! {
                return ::caravan_rpc::server::HandlerOutcome::BadArgument(
                    format!("missing required parameter {:?}", #p_wire),
                );
            },
        };

        decode_blocks.push(quote! {
            let #p_ident: #owned_ty = match __args.remove(#p_wire) {
                ::std::option::Option::Some(__raw) => match #decode_expr {
                    ::std::result::Result::Ok(__t) => __t,
                    ::std::result::Result::Err(::caravan_rpc::codec::CodecError::InvalidContract(__e)) => {
                        return ::caravan_rpc::server::HandlerOutcome::Internal(__e);
                    }
                    ::std::result::Result::Err(::caravan_rpc::codec::CodecError::InvalidValue(__e)) => {
                        return ::caravan_rpc::server::HandlerOutcome::BadArgument(
                            format!("argument {:?}: {}", #p_wire, __e),
                        );
                    }
                },
                ::std::option::Option::None => { #missing_arm }
            };
        });
        call_args.push((p.call_expr.clone(), extra));
    }

    let extra_bindings: Vec<TokenStream2> = call_args.iter().map(|(_, e)| e.clone()).collect();
    let invoke_args: Vec<TokenStream2> = call_args.iter().map(|(c, _)| c.clone()).collect();

    let encode_ok = if m.ok_carrier.is_identity() {
        quote! { ::caravan_rpc::codec::to_wire_value(&__ok) }
    } else {
        let wire_expr = m.ok_carrier.to_wire_ref_expr(quote! { &__ok }, 0);
        quote! { ::caravan_rpc::codec::to_wire_value(&(#wire_expr)) }
    };

    let finish_result = quote! {
        match __res {
            ::std::result::Result::Ok(__ok) => match #encode_ok {
                ::std::result::Result::Ok(__v) => ::caravan_rpc::server::HandlerOutcome::Ok(__v),
                ::std::result::Result::Err(__e) => {
                    ::caravan_rpc::server::HandlerOutcome::Internal(format!("encode result: {}", __e))
                }
            },
            ::std::result::Result::Err(__err) => {
                use ::caravan_rpc::errors::{
                    EncodeDisplayWireError as _, EncodeStructuredWireError as _,
                };
                let __rem = (&&::caravan_rpc::errors::WireErrorEncoder(&__err)).encode_wire_error();
                ::caravan_rpc::server::HandlerOutcome::LogicalErr(__rem)
            }
        }
    };

    let invoke_block = match mode {
        TraitMode::Async => quote! {
            let __res = ::caravan_rpc::with_trace_context_async(
                __tc,
                async move {
                    #(#extra_bindings)*
                    <dyn #trait_ident>::#method_ident(&*__impl_arc #(, #invoke_args)*).await
                },
            ).await;
            #finish_result
        },
        TraitMode::Sync => quote! {
            let __join = ::caravan_rpc::__macro_support::tokio::task::spawn_blocking(move || {
                ::caravan_rpc::with_trace_context(__tc, move || {
                    #(#extra_bindings)*
                    let __res = <dyn #trait_ident>::#method_ident(&*__impl_arc #(, #invoke_args)*);
                    #finish_result
                })
            }).await;
            match __join {
                ::std::result::Result::Ok(__outcome) => __outcome,
                ::std::result::Result::Err(_) => {
                    ::caravan_rpc::server::HandlerOutcome::Internal(
                        ::std::string::String::from("internal server error"),
                    )
                }
            }
        },
    };

    let interface_str = unraw_ident_string(trait_ident);
    quote! {
        let #handler_ident: ::caravan_rpc::server::MethodHandler = {
            ::std::sync::Arc::new(
                move |mut __args: ::caravan_rpc::server::ArgsMap, __tc: ::caravan_rpc::TraceContext| {
                    ::std::boxed::Box::pin(async move {
                        let __known: &[&str] = &[#(#known_names),*];
                        for __k in __args.keys() {
                            if !__known.contains(&__k.as_str()) {
                                return ::caravan_rpc::server::HandlerOutcome::BadArgument(
                                    format!("unknown parameter {:?}", __k),
                                );
                            }
                        }
                        #(#decode_blocks)*
                        // The provider for this call: the one registered now.
                        let __impl_arc = match ::caravan_rpc::__macro_support::provider::<dyn #trait_ident>() {
                            ::std::option::Option::Some(__a) => __a,
                            ::std::option::Option::None => {
                                return ::caravan_rpc::server::HandlerOutcome::Internal(
                                    ::std::format!("no provider is registered for {}", #interface_str),
                                );
                            }
                        };
                        #invoke_block
                    })
                },
            )
        };
    }
}

fn unraw_ident_string(ident: &Ident) -> String {
    let s = ident.to_string();
    s.strip_prefix("r#").map(str::to_owned).unwrap_or(s)
}

fn is_wire_identifier(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_lowercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_')
}

fn is_interface_identifier(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_uppercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_alphanumeric())
}

/// Acronym-aware PascalCase / CamelCase to snake_case conversion.
/// Examples:
/// - `Embedder` -> `embedder`
/// - `VectorReader` -> `vector_reader`
/// - `LLMExtraction` -> `llm_extraction`
/// - `HTTPClient` -> `http_client`
fn to_snake_case(s: &str) -> String {
    let chars: Vec<char> = s.chars().collect();
    let mut out = String::with_capacity(s.len() + 4);
    for (i, &ch) in chars.iter().enumerate() {
        if ch.is_uppercase() {
            if i > 0 && chars[i - 1] != '_' {
                let prev_is_lower_or_digit =
                    chars[i - 1].is_lowercase() || chars[i - 1].is_ascii_digit();
                let next_is_lower = chars.get(i + 1).is_some_and(|c| c.is_lowercase());
                if prev_is_lower_or_digit || (chars[i - 1].is_uppercase() && next_is_lower) {
                    out.push('_');
                }
            }
            for low in ch.to_lowercase() {
                out.push(low);
            }
        } else {
            out.push(ch);
        }
    }
    out
}

fn to_pascal_case(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut capitalize_next = true;
    for ch in s.chars() {
        if ch == '_' {
            capitalize_next = true;
        } else if capitalize_next {
            for up in ch.to_uppercase() {
                out.push(up);
            }
            capitalize_next = false;
        } else {
            out.push(ch);
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn acronym_aware_snake_case() {
        assert_eq!(to_snake_case("Embedder"), "embedder");
        assert_eq!(to_snake_case("VectorReader"), "vector_reader");
        assert_eq!(to_snake_case("LLMExtraction"), "llm_extraction");
        assert_eq!(to_snake_case("HTTPClient"), "http_client");
        assert_eq!(to_snake_case("DemoLlmClient"), "demo_llm_client");
        assert_eq!(to_snake_case("S3BlobStore"), "s3_blob_store");
    }

    #[test]
    fn snake_to_pascal_case() {
        assert_eq!(to_pascal_case("echo_optional"), "EchoOptional");
        assert_eq!(to_pascal_case("ping"), "Ping");
    }
}
