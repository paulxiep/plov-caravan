//! The expansion of `#[wagon]` on a trait.
//!
//! `#[wagon]` enforces the Wire 2 trait contract at compile time:
//! - Every method must take `&self` and return `Result<T, E>` where
//!   `E: From<caravan_rpc::RpcError> + std::fmt::Display`.
//! - Every method in a trait must be uniformly sync or uniformly `async fn`.
//! - Parameters may be owned or supported borrowed types (`&str`, `&[u8]`,
//!   `&[&str]`, `&[T]`, or `&T` where `T` contains no references/lifetimes).
//! - Optional parameters are marked with `#[default = <expr>]`.
//! - A method or a parameter whose wire name Rust cannot spell carries
//!   `#[wire(name = "…")]`; the generated client, call builders and server
//!   routes use the wire name on the wire and the Rust name in Rust.
//!
//! The expansion gives `dyn Trait` one role. A wagon declares its interface:
//! its role satisfies `caravan_rpc::Servable`, the bound that lets it be
//! provided and served, and it has server routes. A generated caller
//! (`include_interface!("…", caller)`) calls an interface declared elsewhere:
//! it keeps the checks, the metadata, the client and the transport, and has
//! neither the bound nor the routes.
//!
//! A described wagon (`#[wagon(description = "…")]`) is expanded the same way,
//! and the hooks below add what its description requires: the build-time
//! checks ([`crate::check`]), the file's tracking ([`crate::anchor`]), the
//! version, the presence check in the generated decoders
//! ([`crate::presence`]) and the export entry ([`crate::export`]).

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::{format_ident, quote};
use syn::spanned::Spanned;
use syn::{
    Attribute, FnArg, GenericArgument, Ident, ItemTrait, Meta, Pat, PathArguments,
    ReturnType, TraitItem, TraitItemFn, Type,
};

use crate::anchor::{self, Described};
use crate::args::{self, WagonArgs};
use crate::defaults::DefaultAttr;
use crate::{check, export, presence};

#[derive(Clone, Copy, PartialEq, Eq)]
pub(crate) enum TraitMode {
    Sync,
    Async,
}

pub(crate) enum CarrierShape {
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

/// The text of the `Box<str>` named `__raw`.
fn raw_text() -> TokenStream2 {
    quote! { &*__raw }
}

/// `collection` collected from `source` (anything `IntoIterator`) mapped by
/// `closure`, every call written with its full path: generated code calls no
/// method by name, so no trait of the author's in scope can stand in for it.
fn mapped(source: TokenStream2, closure: TokenStream2, collection: TokenStream2) -> TokenStream2 {
    quote! {
        ::core::iter::Iterator::collect::<#collection>(::core::iter::Iterator::map(
            ::core::iter::IntoIterator::into_iter(#source),
            #closure,
        ))
    }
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
                ::caravan_rpc::codec::ByteSliceRef(::std::vec::Vec::as_slice(#expr))
            },
            CarrierShape::Option { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.to_wire_ref_expr(quote! { #v }, depth + 1);
                quote! {
                    ::std::option::Option::map(::std::option::Option::as_ref(#expr), |#v| #inner_expr)
                }
            }
            CarrierShape::Vec { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.to_wire_ref_expr(quote! { #v }, depth + 1);
                mapped(
                    quote! { #expr },
                    quote! { |#v| #inner_expr },
                    quote! { ::std::vec::Vec<_> },
                )
            }
            CarrierShape::Map {
                map_path,
                val_shape,
                ..
            } => {
                let k = format_ident!("__caravan_k{}", depth);
                let v = format_ident!("__caravan_v{}", depth);
                let val_expr = val_shape.to_wire_ref_expr(quote! { #v }, depth + 1);
                mapped(
                    quote! { #expr },
                    quote! { |(#k, #v)| (#k, #val_expr) },
                    quote! { #map_path<_, _> },
                )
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
                quote! { ::std::option::Option::map(#expr, |#v| #inner_expr) }
            }
            CarrierShape::Vec { inner, .. } => {
                let v = format_ident!("__caravan_v{}", depth);
                let inner_expr = inner.from_carrier_expr(quote! { #v }, depth + 1);
                mapped(
                    quote! { #expr },
                    quote! { |#v| #inner_expr },
                    quote! { ::std::vec::Vec<_> },
                )
            }
            CarrierShape::Map {
                map_path,
                val_shape,
                ..
            } => {
                let k = format_ident!("__caravan_k{}", depth);
                let v = format_ident!("__caravan_v{}", depth);
                let val_expr = val_shape.from_carrier_expr(quote! { #v }, depth + 1);
                mapped(
                    quote! { #expr },
                    quote! { |(#k, #v)| (#k, #val_expr) },
                    quote! { #map_path<_, _> },
                )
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

pub(crate) enum ParamWire {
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
pub(crate) enum BorrowKind {
    NotBorrowed,
    Str,
    Slice,
    OptionDeref,
    SliceOfStr,
    SliceOfByteSlices,
    Ref,
}

/// One parameter of a `#[wagon]` method, as the hooks see it.
pub(crate) struct ParamSpec {
    pub(crate) ident: Ident,
    /// The Rust name, without `r#`: the generated Rust items use it.
    pub(crate) rust_name: String,
    /// The name on the wire: `#[wire(name = "…")]`, or the Rust name.
    pub(crate) wire_name: String,
    pub(crate) orig_ty: Type,
    /// The owned type the wire carries (`String` for `&str`, …).
    pub(crate) owned_ty: TokenStream2,
    pub(crate) call_expr: TokenStream2,
    pub(crate) extra_binding: Option<TokenStream2>,
    pub(crate) wire: ParamWire,
    pub(crate) borrow_kind: BorrowKind,
    /// The default the author wrote, `#[default = <expr>]` or
    /// `#[default(json = "…")]`, if the parameter is optional.
    pub(crate) default: Option<DefaultAttr>,
}

impl ParamSpec {
    /// The type the codec encodes and decodes for this parameter: the owned
    /// type with each `Vec<u8>` the SDK carries as bytes written
    /// `caravan_rpc::codec::Bytes`. The build-time checks compare this type,
    /// not the one the signature names, with the description, so what they
    /// accept is what goes on the wire.
    pub(crate) fn wire_ty(&self) -> TokenStream2 {
        let bytes = quote! { ::caravan_rpc::codec::Bytes };
        match &self.wire {
            ParamWire::ByteSlice => bytes,
            ParamWire::OptionByteSlice => quote! { ::std::option::Option<#bytes> },
            ParamWire::SliceOfByteSlices => quote! { ::std::vec::Vec<#bytes> },
            ParamWire::SliceOfCarrier(elem) => {
                let elem = elem.carrier_ty();
                quote! { ::std::vec::Vec<#elem> }
            }
            ParamWire::Owned(shape) | ParamWire::RefToCarrier(shape) => {
                if shape.is_identity() {
                    self.owned_ty.clone()
                } else {
                    shape.carrier_ty()
                }
            }
        }
    }

    fn setter_ident(&self) -> Ident {
        if self.rust_name == "send" {
            // `send` is the builder's dispatch; its setter takes another name.
            format_ident!("_send")
        } else {
            self.ident.clone()
        }
    }
}

/// One `#[wagon]` method, as the hooks see it.
pub(crate) struct MethodSpec {
    pub(crate) ident: Ident,
    /// The Rust name, without `r#`: the generated Rust items use it.
    pub(crate) rust_name: String,
    /// The name on the wire: `#[wire(name = "…")]`, or the Rust name.
    pub(crate) wire_name: String,
    pub(crate) ok_ty: Type,
    pub(crate) err_ty: Type,
    ok_carrier: CarrierShape,
    pub(crate) params: Vec<ParamSpec>,
    pub(crate) cleaned_fn: TraitItemFn,
}

impl MethodSpec {
    /// The type the codec encodes and decodes for the result, as
    /// [`ParamSpec::wire_ty`] gives a parameter's.
    pub(crate) fn ok_wire_ty(&self) -> TokenStream2 {
        self.ok_carrier.carrier_ty()
    }
}

/// Expand `#[wagon(...)]` on `item`.
pub(crate) fn expand(args: WagonArgs, item: ItemTrait) -> syn::Result<TokenStream2> {
    expand_described(&item, &args, || match &args.description {
        Some(lit) => Ok(Some(anchor::load(lit, &item.ident.to_string())?)),
        None => Ok(None),
    })
}

/// The expansion of a wire trait, with the description `load` reads (`None`
/// for a wagon without one).
pub(crate) fn expand_described(
    item: &ItemTrait,
    wagon_args: &WagonArgs,
    load: impl FnOnce() -> syn::Result<Option<Described>>,
) -> syn::Result<TokenStream2> {
    let trait_ident = &item.ident;
    let vis = &item.vis;
    // The Rust name names the generated Rust items; the interface name is the
    // name on the wire.
    let rust_iface = unraw_ident_string(trait_ident);
    let interface_str = match &wagon_args.name {
        Some(lit) => {
            let name = lit.value();
            if !args::is_type_name(&name) {
                return Err(syn::Error::new_spanned(
                    lit,
                    "#[wagon(name = ...)] must match ^[A-Z][A-Za-z0-9]*$",
                ));
            }
            name
        }
        None => {
            if !args::is_type_name(&rust_iface) {
                return Err(syn::Error::new_spanned(
                    trait_ident,
                    "#[wagon] trait name must match ^[A-Z][A-Za-z0-9]*$",
                ));
            }
            rust_iface.clone()
        }
    };

    if !item.generics.params.is_empty() {
        return Err(syn::Error::new_spanned(
            &item.generics,
            "#[wagon] traits cannot have generic or lifetime parameters; a trait that stays in its process is an ordinary trait, not a wagon",
        ));
    }

    // The description, read and anchored before anything walks the trait's
    // types, so that a type deeper than the described limit is refused first.
    let described = load()?;
    if let Some(described) = &described {
        check::refuse_deep(described, item)?;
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
                // `#[async_trait]` above `#[wagon]` has already turned each
                // `async fn` into a function returning a boxed future, with
                // a lifetime `'async_trait`: told so, rather than that the
                // method returns no `Result`. A lifetime of that name on a
                // method that returns one is the author's own.
                let returns_result = parse_result_return_type(&m.sig).is_ok();
                for lt in m.sig.generics.lifetimes() {
                    if lt.lifetime.ident == "async_trait" && !returns_result {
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
                    "#[wagon] traits cannot declare associated types; a trait that stays in its process is an ordinary trait, not a wagon",
                ));
            }
            TraitItem::Const(c) => {
                return Err(syn::Error::new_spanned(
                    c,
                    "#[wagon] traits cannot declare associated constants; a trait that stays in its process is an ordinary trait, not a wagon",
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

    let mut methods: Vec<MethodSpec> = Vec::new();
    let mut cleaned_trait = item.clone();
    cleaned_trait.items.clear();

    for trait_item in &item.items {
        if let TraitItem::Fn(m) = trait_item {
            let spec = parse_method(m, described.is_some())?;
            if methods
                .iter()
                .any(|other| other.wire_name == spec.wire_name)
            {
                return Err(syn::Error::new_spanned(
                    &m.sig.ident,
                    format!(
                        "two methods of this #[wagon] trait have the wire name {:?}",
                        spec.wire_name
                    ),
                ));
            }
            // The generated items are named from each method's Rust name in
            // PascalCase (`<Trait><Method>Call`), so two methods whose names
            // differ only in their underscores (`item_2`, `item2`) would name
            // the same items.
            if let Some(other) = methods
                .iter()
                .find(|other| to_pascal_case(&other.rust_name) == to_pascal_case(&spec.rust_name))
            {
                return Err(syn::Error::new_spanned(
                    &m.sig.ident,
                    format!(
                        "methods `{}` and `{}` have one camelCase form, `{}`, from which the code this trait generates is named (`{}`); rename one",
                        other.rust_name,
                        spec.rust_name,
                        camel_form(&spec.rust_name),
                        call_builder_name(&rust_iface, &spec.rust_name),
                    ),
                ));
            }
            cleaned_trait
                .items
                .push(TraitItem::Fn(spec.cleaned_fn.clone()));
            methods.push(spec);
        }
    }

    // Hook: the description's build-time checks.
    let description_checks = check::emit(&check::Input {
        described: described.as_ref(),
        interface: &interface_str,
        trait_ident,
        methods: &methods,
    })?;
    // Hook: the file's tracking, so that a change to it alone rebuilds.
    let tracking = described
        .as_ref()
        .map(anchor::emit_tracking)
        .unwrap_or_default();
    // Hook: the version the description states, for the metadata.
    let version = match described.as_ref().and_then(Described::version) {
        Some(v) => quote! { ::std::option::Option::Some(#v) },
        None => quote! { ::std::option::Option::None },
    };
    // A described wagon compiled in an export build says so in its metadata:
    // the binary may write the description, and refuses to serve or call.
    let export_mark = match &described {
        Some(d) if d.mode == anchor::Mode::Export => quote! { .__in_export_build() },
        _ => quote! {},
    };
    // Hook: the export entry for `caravan_rpc::export::<dyn Trait>`.
    let export_entry = export::emit(&export::Input {
        described: described.as_ref(),
        interface: &interface_str,
        trait_ident,
        methods: &methods,
    });

    let extra_async_trait_on_trait = if mode == TraitMode::Async && !has_async_trait_attr {
        quote! { #[::caravan_rpc::__macro_support::async_trait::async_trait] }
    } else {
        quote! {}
    };

    let async_trait_on_impl = match mode {
        TraitMode::Sync => quote! {},
        TraitMode::Async => quote! { #[::caravan_rpc::__macro_support::async_trait::async_trait] },
    };

    let client_struct = format_ident!("{}HttpClient", rust_iface);
    let snake_name = to_snake_case(&rust_iface);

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
        let (builder_def, builder_ctor) = emit_call_builder(
            &wire_mod,
            &client_struct,
            vis,
            m,
            &rust_iface,
            mode,
            described.as_ref(),
        );
        call_builder_defs.push(builder_def);
        call_builder_constructors.push(builder_ctor);
        client_methods.push(emit_client_trait_method(
            &wire_mod,
            &client_struct,
            &call_builder_ident(&rust_iface, m),
            m,
            mode,
        )?);
        proxy_methods.push(emit_proxy_method(trait_ident, m, mode)?);
    }
    let proxy_struct = format_ident!("__Caravan{}Client", rust_iface);
    let wire_client_mod = emit_wire_client_mod(&wire_mod, &client_struct, &methods, mode);

    // The one role of `dyn Trait`: a declaration may provide and serve, a
    // generated caller only calls. Rust refuses a second implementation.
    let role = if wagon_args.caller {
        quote! { Caller }
    } else {
        quote! { Declaration }
    };
    // Only a declaration has server routes.
    let serving = if wagon_args.caller {
        quote! {}
    } else {
        emit_serving(&Serving {
            trait_ident,
            interface: &interface_str,
            snake_name: &snake_name,
            methods: &methods,
            mode,
            described: described.as_ref(),
        })
    };

    Ok(quote! {
        #extra_async_trait_on_trait
        #cleaned_trait

        ::caravan_rpc::__macro_support::inventory::submit! {
            ::caravan_rpc::WagonMetadata::__new(#interface_str, #version) #export_mark
        }

        impl ::caravan_rpc::__macro_support::Wagon for dyn #trait_ident {
            type Role = ::caravan_rpc::__macro_support::#role;
        }

        #serving

        #tracking
        #description_checks
        #export_entry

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
                            #wire_mod::__caravan_over(__remote),
                        );
                        ::std::boxed::Box::new(__adapter)
                    },
                    construct_client: #wire_mod::__caravan_construct_client,
                }
            }
        }
    })
}

/// What a declaration's serving items are made from.
struct Serving<'a> {
    trait_ident: &'a Ident,
    /// The interface name on the wire.
    interface: &'a str,
    snake_name: &'a str,
    methods: &'a [MethodSpec],
    mode: TraitMode,
    described: Option<&'a Described>,
}

/// What only a declaration has: the server routes the one serving path builds.
fn emit_serving(s: &Serving<'_>) -> TokenStream2 {
    let trait_ident = s.trait_ident;
    let interface_str = s.interface;
    let live_router_fn = format_ident!("__caravan_{}_rpc_router", s.snake_name);
    let mut handler_bindings = Vec::new();
    let mut router_chain = Vec::new();
    for m in s.methods {
        let handler_ident = format_ident!("__caravan_handler_{}", m.rust_name);
        handler_bindings.push(emit_server_handler(
            trait_ident,
            interface_str,
            m,
            &handler_ident,
            s.mode,
            s.described,
        ));
        let method_str = &m.wire_name;
        router_chain.push(quote! {
            let __router = ::caravan_rpc::server::RpcRouter::add_method(__router, #method_str, #handler_ident);
        });
    }
    quote! {
        ::caravan_rpc::__macro_support::if_server! {
            const _: () = {
                // The routes the one serving path builds after the serving
                // checks: each call goes to the provider registered then.
                fn #live_router_fn(
                    __sealed: ::caravan_rpc::__macro_support::Sealed,
                ) -> ::caravan_rpc::server::RpcRouter {
                    #(#handler_bindings)*
                    let __router = ::caravan_rpc::server::RpcRouter::new(__sealed, #interface_str);
                    #(#router_chain)*
                    __router
                }

                ::caravan_rpc::__macro_support::inventory::submit! {
                    ::caravan_rpc::HttpServerFactory {
                        interface_name: #interface_str,
                        build_router: #live_router_fn,
                    }
                }
            };
        }
    }
}

/// The wire client's own module. It holds the storage only, and names nothing
/// the user wrote: every path in it starts with `::caravan_rpc` or `::std`.
///
/// * the client struct, whose `remote` field is private to this module;
/// * `pub(super)` `over`, which builds the client around a `Remote` (only the
///   SDK makes one) for the factories in the declaring scope;
/// * a `pub(super)` `Method` enum of the trait's methods, each variant named
///   after the Rust method and answering its wire name, and the `pub(super)`
///   dispatch, which takes one of them, never a free string, and calls the
///   bound `Remote`;
/// * `construct_client`, the factory of the client itself.
fn emit_wire_client_mod(
    wire_mod: &Ident,
    client_struct: &Ident,
    methods: &[MethodSpec],
    mode: TraitMode,
) -> TokenStream2 {
    // The variants are made here at the call site from the Rust names (a wire
    // name such as `self` cannot be an identifier): never the user's tokens.
    let variants: Vec<Ident> = methods
        .iter()
        .map(|m| Ident::new_raw(&m.rust_name, Span::call_site()))
        .collect();
    let wire_names: Vec<&str> = methods.iter().map(|m| m.wire_name.as_str()).collect();
    let args_map = quote! {
        ::caravan_rpc::__macro_support::serde_json::Map<
            ::std::string::String,
            ::caravan_rpc::__macro_support::serde_json::Value,
        >
    };
    let failure = quote! { ::caravan_rpc::__macro_support::CallFailure };
    let dispatch = match mode {
        TraitMode::Sync => quote! {
            /// Send one call of `method` to the bound interface and wait for
            /// its result.
            pub(super) fn __caravan_dispatch_sync(
                &self,
                __caravan_method: __CaravanMethod,
                __caravan_args: &#args_map,
            ) -> ::std::result::Result<::std::boxed::Box<::core::primitive::str>, #failure> {
                ::caravan_rpc::__macro_support::Remote::dispatch_sync(
                    &self.__caravan_remote,
                    __CaravanMethod::__caravan_wire_name(__caravan_method),
                    __caravan_args,
                )
            }
        },
        TraitMode::Async => quote! {
            /// Send one call of `method` to the bound interface.
            pub(super) async fn __caravan_dispatch_async(
                &self,
                __caravan_method: __CaravanMethod,
                __caravan_args: &#args_map,
            ) -> ::std::result::Result<::std::boxed::Box<::core::primitive::str>, #failure> {
                ::caravan_rpc::__macro_support::Remote::dispatch_async(
                    &self.__caravan_remote,
                    __CaravanMethod::__caravan_wire_name(__caravan_method),
                    __caravan_args,
                )
                .await
            }
        },
    };
    quote! {
        #[doc(hidden)]
        mod #wire_mod {
            /// This trait's wire client: call builders that leave an optional
            /// argument off the wire when it is not set. Get one, after the
            /// caller checks, from `caravan_rpc::client_with`.
            #[allow(missing_debug_implementations)]
            pub struct #client_struct {
                __caravan_remote: ::caravan_rpc::__macro_support::Remote,
            }

            /// The trait's own methods: the only calls the dispatch sends,
            /// each by its wire name.
            #[allow(non_camel_case_types, dead_code)]
            #[derive(Clone, Copy)]
            pub(super) enum __CaravanMethod {
                #(#variants,)*
            }

            impl __CaravanMethod {
                fn __caravan_wire_name(self) -> &'static str {
                    match self {
                        #(__CaravanMethod::#variants => #wire_names,)*
                    }
                }
            }

            impl #client_struct {
                #dispatch
            }

            /// The client over a transport only the SDK makes, bound to this
            /// trait's interface after the caller checks.
            pub(super) fn __caravan_over(
                __caravan_remote: ::caravan_rpc::__macro_support::Remote,
            ) -> #client_struct {
                #client_struct { __caravan_remote }
            }

            /// The wire client as an `Arc<Client>`, for its call builders.
            pub(super) fn __caravan_construct_client(
                __caravan_remote: ::caravan_rpc::__macro_support::Remote,
            ) -> ::std::boxed::Box<dyn ::std::any::Any + ::std::marker::Send + ::std::marker::Sync> {
                ::std::boxed::Box::new(::std::sync::Arc::new(#client_struct { __caravan_remote }))
            }
        }
    }
}

/// The method `m` of a wire trait. On a wagon with a description the macro
/// reads `#[wire(name = …)]` on the method and refuses `#[default]` there; on
/// one without, it reads no attribute of the method and passes each through
/// untouched, so an attribute macro of the author's of any name (`wire` and
/// `default` among them) runs on the emitted trait as written.
fn parse_method(m: &TraitItemFn, described: bool) -> syn::Result<MethodSpec> {
    let method_ident = m.sig.ident.clone();
    let rust_name = unraw_ident_string(&method_ident);

    // The wire name: on a described wagon `#[wire(name = "…")]`, taken off
    // the emitted trait, or the Rust name.
    let mut cleaned_fn = m.clone();
    let taken = if described {
        args::take_wire_name(&mut cleaned_fn.attrs)?
    } else {
        None
    };
    let wire_name = match taken {
        Some(lit) => {
            let name = lit.value();
            if !args::is_member_name(&name) {
                return Err(syn::Error::new_spanned(
                    lit,
                    "#[wire(name = ...)] on a #[wagon] method must match ^[a-z][a-z0-9_]*$",
                ));
            }
            name
        }
        None => {
            if !args::is_member_name(&rust_name) {
                return Err(syn::Error::new_spanned(
                    &m.sig.ident,
                    "#[wagon] method name must match ^[a-z][a-z0-9_]*$",
                ));
            }
            rust_name.clone()
        }
    };

    if m.sig.generics.type_params().next().is_some()
        || m.sig.generics.const_params().next().is_some()
    {
        return Err(syn::Error::new_spanned(
            &m.sig.generics,
            "#[wagon] methods cannot have generic type or const parameters",
        ));
    }
    // The provider is served as `dyn Trait`, on which a method bounded
    // `Self: Sized` cannot be called.
    if let Some(bound) = self_sized_bound(&m.sig.generics) {
        return Err(syn::Error::new_spanned(
            bound,
            "a #[wagon] method cannot be bounded `where Self: Sized`: the provider is served as `dyn Trait`, on which such a method cannot be called; a trait that stays in its process is an ordinary trait, not a wagon",
        ));
    }

    // A default belongs on a parameter, not on the receiver, nor on a
    // described wagon's method. A bare wagon's method keeps its attributes.
    let method_attrs: &[Attribute] = if described { &m.attrs } else { &[] };
    let misplaced = method_attrs
        .iter()
        .chain(match m.sig.inputs.first() {
            Some(FnArg::Receiver(rec)) => rec.attrs.iter(),
            _ => [].iter(),
        })
        .find(|a| a.path().is_ident("default"));
    if let Some(attr) = misplaced {
        return Err(syn::Error::new_spanned(
            attr,
            "#[default] belongs on a parameter after `&self`, as in `fn m(&self, #[default = 3] n: i64)`; the method and `&self` take none",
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

    // Parse parameters and strip `#[default = <expr>]` and `#[wire(...)]` from
    // the emitted trait signature.
    let mut params: Vec<ParamSpec> = Vec::new();
    for input in cleaned_fn.sig.inputs.iter_mut().skip(1) {
        let FnArg::Typed(pat_type) = input else {
            return Err(syn::Error::new_spanned(
                input,
                "unexpected receiver parameter",
            ));
        };

        let default = extract_default_attr(&mut pat_type.attrs)?;
        let wire_attr = args::take_wire_name(&mut pat_type.attrs)?;
        let param_ident = match &*pat_type.pat {
            Pat::Ident(pi) if pi.subpat.is_none() => pi.ident.clone(),
            other => {
                return Err(syn::Error::new_spanned(
                    other,
                    "#[wagon] method parameters must be simple identifiers",
                ));
            }
        };
        let param_rust_name = unraw_ident_string(&param_ident);
        let wire_name = match wire_attr {
            Some(lit) => {
                let name = lit.value();
                if !args::is_member_name(&name) {
                    return Err(syn::Error::new_spanned(
                        lit,
                        "#[wire(name = ...)] on a #[wagon] parameter must match ^[a-z][a-z0-9_]*$",
                    ));
                }
                name
            }
            None => {
                if !args::is_member_name(&param_rust_name) {
                    return Err(syn::Error::new_spanned(
                        &param_ident,
                        "#[wagon] parameter name must match ^[a-z][a-z0-9_]*$",
                    ));
                }
                param_rust_name.clone()
            }
        };
        if params.iter().any(|p| p.wire_name == wire_name) {
            return Err(syn::Error::new_spanned(
                &param_ident,
                format!("two parameters of this method have the wire name {wire_name:?}"),
            ));
        }

        let (owned_ty, call_expr, extra_binding, wire, borrow_kind) =
            lower_param_type(&pat_type.ty, &param_ident, &param_rust_name)?;

        params.push(ParamSpec {
            ident: param_ident,
            rust_name: param_rust_name,
            wire_name,
            orig_ty: (*pat_type.ty).clone(),
            owned_ty,
            call_expr,
            extra_binding,
            wire,
            borrow_kind,
            default,
        });
    }

    Ok(MethodSpec {
        ident: method_ident,
        rust_name,
        wire_name,
        ok_ty,
        err_ty,
        ok_carrier,
        params,
        cleaned_fn,
    })
}

/// The parameter's default, taken off the emitted signature, recorded with
/// the attribute the author wrote it in.
fn extract_default_attr(attrs: &mut Vec<Attribute>) -> syn::Result<Option<DefaultAttr>> {
    let mut default: Option<DefaultAttr> = None;
    let mut kept = Vec::with_capacity(attrs.len());
    for attr in attrs.drain(..) {
        if attr.path().is_ident("default") {
            if default.is_some() {
                return Err(syn::Error::new_spanned(
                    attr,
                    "duplicate #[default = ...] attribute on parameter",
                ));
            }
            match attr.meta {
                Meta::NameValue(nv) => {
                    default = Some(DefaultAttr::Rust(nv.value));
                }
                Meta::List(list) => {
                    default = Some(DefaultAttr::Json(crate::defaults::json_attr(&list)?));
                }
                other => {
                    return Err(syn::Error::new_spanned(
                        other,
                        "expected #[default = <expr>] or #[default(json = \"<JSON>\")]",
                    ));
                }
            }
        } else {
            kept.push(attr);
        }
    }
    *attrs = kept;
    Ok(default)
}

fn parse_result_return_type(sig: &syn::Signature) -> syn::Result<(Type, Type)> {
    let ReturnType::Type(_, ty) = &sig.output else {
        return Err(syn::Error::new_spanned(
            sig,
            "#[wagon] methods must return Result<T, E> where E: From<caravan_rpc::RpcError> + Display (a trait that stays in its process is an ordinary trait, not a wagon)",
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
        "#[wagon] methods must return Result<T, E> with explicit Ok and Err types where E: From<caravan_rpc::RpcError> + Display (a trait that stays in its process is an ordinary trait, not a wagon)",
    ))
}

/// The predicate of a method's `where` clause that bounds `Self` by `Sized`.
fn self_sized_bound(generics: &syn::Generics) -> Option<&syn::PredicateType> {
    generics
        .where_clause
        .as_ref()?
        .predicates
        .iter()
        .find_map(|predicate| match predicate {
            syn::WherePredicate::Type(p)
                if matches!(&p.bounded_ty, Type::Path(t) if t.qself.is_none() && t.path.is_ident("Self"))
                    && p.bounds.iter().any(|b| {
                        matches!(b, syn::TypeParamBound::Trait(t)
                            if matches!(t.modifier, syn::TraitBoundModifier::None)
                                && {
                                    let names: Vec<String> =
                                        t.path.segments.iter().map(|s| s.ident.to_string()).collect();
                                    matches!(
                                        names.iter().map(String::as_str).collect::<Vec<_>>().as_slice(),
                                        ["Sized"] | ["std" | "core", "marker", "Sized"]
                                    )
                                })
                    }) =>
            {
                Some(p)
            }
            _ => None,
        })
}

fn lower_param_type(
    ty: &Type,
    ident: &Ident,
    rust_name: &str,
) -> syn::Result<(
    TokenStream2,
    TokenStream2,
    Option<TokenStream2>,
    ParamWire,
    BorrowKind,
)> {
    // A type a `macro_rules!` macro passed as `$t:ty` arrives in an invisible
    // group: the type inside it is the parameter's type.
    if let Type::Group(g) = ty {
        return lower_param_type(&g.elem, ident, rust_name);
    }
    // Supported borrowed Option<&str> and Option<&[u8]>.
    if let Some(opt_inner) = unwrap_option_type(ty)
        && let Type::Reference(r) = opt_inner
        && r.mutability.is_none()
    {
        if is_str_path(&r.elem) {
            return Ok((
                quote! { ::std::option::Option<::std::string::String> },
                quote! { ::std::option::Option::as_deref(&#ident) },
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
                quote! { ::std::option::Option::as_deref(&#ident) },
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
                quote! { ::std::string::String::as_str(&#ident) },
                None,
                ParamWire::Owned(CarrierShape::Identity(quote! { ::std::string::String })),
                BorrowKind::Str,
            ));
        }
        if let Type::Slice(slice) = inner {
            if is_u8_path(&slice.elem) {
                return Ok((
                    quote! { ::std::vec::Vec<u8> },
                    quote! { ::std::vec::Vec::as_slice(&#ident) },
                    None,
                    ParamWire::ByteSlice,
                    BorrowKind::Slice,
                ));
            }
            if let Type::Reference(inner_ref) = &*slice.elem
                && inner_ref.mutability.is_none()
            {
                if is_str_path(&inner_ref.elem) {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", rust_name);
                    return Ok((
                        quote! { ::std::vec::Vec<::std::string::String> },
                        quote! { &#borrowed_ident },
                        Some(quote! {
                            let #borrowed_ident: ::std::vec::Vec<&str> = ::core::iter::Iterator::collect(
                                ::core::iter::Iterator::map(
                                    ::core::iter::IntoIterator::into_iter(&#ident),
                                    ::std::string::String::as_str,
                                ),
                            );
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
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", rust_name);
                    return Ok((
                        quote! { ::std::vec::Vec<::std::vec::Vec<u8>> },
                        quote! { &#borrowed_ident },
                        Some(quote! {
                            let #borrowed_ident: ::std::vec::Vec<&[u8]> = ::core::iter::Iterator::collect(
                                ::core::iter::Iterator::map(
                                    ::core::iter::IntoIterator::into_iter(&#ident),
                                    ::std::vec::Vec::as_slice,
                                ),
                            );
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
                    quote! { ::std::vec::Vec::as_slice(&#ident) },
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
            let carrier_elems: Vec<TokenStream2> =
                shapes.iter().map(CarrierShape::carrier_ty).collect();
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
                &::std::option::Option::map(#ident, ::caravan_rpc::codec::ByteSliceRef),
            )
        },
        ParamWire::SliceOfByteSlices => {
            let list = mapped(
                quote! { #ident },
                quote! { |__v| ::caravan_rpc::codec::ByteSliceRef(__v) },
                quote! { ::std::vec::Vec<_> },
            );
            quote! { ::caravan_rpc::codec::to_wire_value(&#list) }
        }
        ParamWire::SliceOfCarrier(elem_shape) => {
            let elem_expr = elem_shape.to_wire_ref_expr(quote! { __caravan_elem }, 0);
            let list = mapped(
                quote! { #ident },
                quote! { |__caravan_elem| #elem_expr },
                quote! { ::std::vec::Vec<_> },
            );
            quote! { ::caravan_rpc::codec::to_wire_value(&#list) }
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

/// The codec's decoding function, `from_wire_str`. Each decoding the
/// expansion builds calls the function it is given, once: this one, or the
/// presence check's ([`crate::presence`]), which the hook passes in rather
/// than finding this path in the tokens built.
pub(crate) fn codec_decode() -> TokenStream2 {
    quote! { ::caravan_rpc::codec::from_wire_str }
}

fn emit_carrier_decode_expr(
    shape: &CarrierShape,
    raw_expr: TokenStream2,
    decode: &TokenStream2,
) -> TokenStream2 {
    let carrier_ty = shape.carrier_ty();
    if shape.is_identity() {
        quote! {
            #decode::<#carrier_ty>(#raw_expr)
        }
    } else {
        let conv = shape.from_carrier_expr(quote! { __caravan_c }, 0);
        quote! {
            ::std::result::Result::map(
                #decode::<#carrier_ty>(#raw_expr),
                |__caravan_c| #conv,
            )
        }
    }
}

fn emit_param_decode_expr(
    owned_ty: &TokenStream2,
    wire: &ParamWire,
    raw_expr: TokenStream2,
    decode: &TokenStream2,
) -> TokenStream2 {
    match wire {
        ParamWire::ByteSlice => quote! {
            ::std::result::Result::map(
                #decode::<::caravan_rpc::codec::Bytes>(#raw_expr),
                ::caravan_rpc::codec::Bytes::into_vec,
            )
        },
        ParamWire::OptionByteSlice => quote! {
            ::std::result::Result::map(
                #decode::<::std::option::Option<::caravan_rpc::codec::Bytes>>(#raw_expr),
                |__opt| ::std::option::Option::map(__opt, ::caravan_rpc::codec::Bytes::into_vec),
            )
        },
        ParamWire::SliceOfByteSlices => {
            let list = mapped(
                quote! { __v },
                quote! { ::caravan_rpc::codec::Bytes::into_vec },
                quote! { ::std::vec::Vec<_> },
            );
            quote! {
                ::std::result::Result::map(
                    #decode::<::std::vec::Vec<::caravan_rpc::codec::Bytes>>(#raw_expr),
                    |__v| #list,
                )
            }
        }
        ParamWire::SliceOfCarrier(elem_shape) => {
            let elem_carrier = elem_shape.carrier_ty();
            let elem_conv = elem_shape.from_carrier_expr(quote! { __caravan_elem }, 0);
            let list = mapped(
                quote! { __v },
                quote! { |__caravan_elem| #elem_conv },
                quote! { ::std::vec::Vec<_> },
            );
            quote! {
                ::std::result::Result::map(
                    #decode::<::std::vec::Vec<#elem_carrier>>(#raw_expr),
                    |__v| #list,
                )
            }
        }
        ParamWire::RefToCarrier(shape) | ParamWire::Owned(shape) => {
            if shape.is_identity() {
                quote! { #decode::<#owned_ty>(#raw_expr) }
            } else {
                emit_carrier_decode_expr(shape, raw_expr, decode)
            }
        }
    }
}

/// The call builder type of method `m`: `<Trait><Method>Call`, from the Rust
/// names.
fn call_builder_ident(rust_iface: &str, m: &MethodSpec) -> Ident {
    format_ident!("{}", call_builder_name(rust_iface, &m.rust_name))
}

/// The name of the call builder of the method `rust_method` (its Rust name,
/// without `r#`) of the trait `rust_iface`: `<Trait><Method>Call`.
pub(crate) fn call_builder_name(rust_iface: &str, rust_method: &str) -> String {
    format!("{rust_iface}{}Call", to_pascal_case(rust_method))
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
    rust_iface: &str,
    mode: TraitMode,
    described: Option<&Described>,
) -> (TokenStream2, TokenStream2) {
    let builder_struct = call_builder_ident(rust_iface, m);
    let call_fn = format_ident!("{}_call", m.rust_name);
    let method_variant = Ident::new_raw(&m.rust_name, Span::call_site());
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
                        ::caravan_rpc::__macro_support::serde_json::Map::insert(
                            __map,
                            <::std::string::String as ::core::convert::From<&str>>::from(#p_wire),
                            __v,
                        );
                    }
                    ::std::result::Result::Err(__e) => {
                        __args = ::std::result::Result::Err(::caravan_rpc::RpcError::Contract(
                            ::caravan_rpc::RpcContractError::new(
                                0,
                                ::caravan_rpc::codec::CODE_BAD_ARGUMENT,
                                ::std::format!("argument {:?}: {}", #p_wire, __e),
                            ),
                        ));
                    }
                }
            }
        };

        if p.default.is_some() {
            let setter = p.setter_ident();
            let doc = format!(
                "Send `{p_wire}`; a call that does not set it leaves it off the wire, and the provider applies its default."
            );
            opt_setters.push(quote! {
                #[doc = #doc]
                #vis fn #setter(mut self, #p_ident: #p_ty) -> Self {
                    let mut __args = self.__caravan_args;
                    #insert_stmt
                    self.__caravan_args = __args;
                    self
                }
            });
        } else {
            req_sig_params.push(quote! { #p_ident: #p_ty });
            req_inserts.push(insert_stmt);
        }
    }

    // Hook: the presence check of a described result, before the codec.
    let decode_res = presence::result(described, m, |decode| {
        emit_carrier_decode_expr(&m.ok_carrier, raw_text(), decode)
    });

    // A failure becomes the method's error type with the details' text when
    // the type decodes declared errors from it (`#[derive(WagonError)]`),
    // else through `From<RpcError>`.
    let convert_failure = quote! {{
        #[allow(unused_imports)]
        use ::caravan_rpc::__macro_support::{ConvertPlain as _, ConvertTyped as _};
        (&&::caravan_rpc::__macro_support::Convert::<#err_ty>::new()).__caravan_convert(__e)
    }};
    let method_wire = &m.wire_name;
    let send_doc = format!("Send the call of `{method_wire}` and return its result.");
    let builder_doc = format!(
        "A call of `{method_wire}`: set the arguments that have defaults, then `send` it."
    );
    let ctor_doc = format!(
        "Start a call of `{method_wire}` with its required arguments; set the others on the builder, then `send` it."
    );
    let send_fn = match mode {
        TraitMode::Sync => quote! {
            #[doc = #send_doc]
            #vis fn send(self) -> ::std::result::Result<#ok_ty, #err_ty> {
                let __args = match self.__caravan_args {
                    ::std::result::Result::Ok(__m) => __m,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                let __raw = match self.__caravan_client.__caravan_dispatch_sync(
                    #wire_mod::__CaravanMethod::#method_variant,
                    &__args,
                ) {
                    ::std::result::Result::Ok(__r) => __r,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(#convert_failure);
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
            #[doc = #send_doc]
            #vis async fn send(self) -> ::std::result::Result<#ok_ty, #err_ty> {
                let __args = match self.__caravan_args {
                    ::std::result::Result::Ok(__m) => __m,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(<#err_ty as ::std::convert::From<::caravan_rpc::RpcError>>::from(__e));
                    }
                };
                let __raw = match self.__caravan_client.__caravan_dispatch_async(
                    #wire_mod::__CaravanMethod::#method_variant,
                    &__args,
                ).await {
                    ::std::result::Result::Ok(__r) => __r,
                    ::std::result::Result::Err(__e) => {
                        return ::std::result::Result::Err(#convert_failure);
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

    // The call takes every required parameter of the method, however many.
    let builder_ctor = quote! {
        #[doc = #ctor_doc]
        #[allow(clippy::too_many_arguments)]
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
                __caravan_client: self,
                __caravan_args: __args,
            }
        }
    };

    let builder_def = quote! {
        #[doc = #builder_doc]
        #[allow(dead_code, missing_debug_implementations)]
        #vis struct #builder_struct<'__caravan_a> {
            __caravan_client: &'__caravan_a #wire_mod::#client_struct,
            __caravan_args: ::std::result::Result<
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

/// The trait method of the wire client: the method's call builder with every
/// argument set, sent. Each call names its type, so that no trait of the
/// author's in scope can answer a method of the same name.
fn emit_client_trait_method(
    wire_mod: &Ident,
    client_struct: &Ident,
    builder_struct: &Ident,
    m: &MethodSpec,
    mode: TraitMode,
) -> syn::Result<TokenStream2> {
    let call_fn = format_ident!("{}_call", m.rust_name);
    let mut req_args = Vec::new();
    let mut setters = Vec::new();
    for p in &m.params {
        let p_ident = &p.ident;
        if p.default.is_some() {
            let setter = p.setter_ident();
            setters.push(quote! { let __caravan_b = #builder_struct::#setter(__caravan_b, #p_ident); });
        } else {
            req_args.push(quote! { #p_ident });
        }
    }

    let start = quote! {
        let __caravan_b = #wire_mod::#client_struct::#call_fn(self #(, #req_args)*);
        #(#setters)*
    };
    let send_expr = match mode {
        TraitMode::Sync => quote! { #start #builder_struct::send(__caravan_b) },
        TraitMode::Async => quote! { #start #builder_struct::send(__caravan_b).await },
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
        let __target = match ::caravan_rpc::__macro_support::ClientRoute::target::<dyn #trait_ident>(&self.0) {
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
    interface_str: &str,
    m: &MethodSpec,
    handler_ident: &Ident,
    mode: TraitMode,
    described: Option<&Described>,
) -> TokenStream2 {
    let method_ident = &m.ident;
    let known_names: Vec<&str> = m.params.iter().map(|p| p.wire_name.as_str()).collect();

    let mut decode_blocks = Vec::new();
    let mut call_args = Vec::new();

    for p in &m.params {
        let p_ident = &p.ident;
        let p_wire = &p.wire_name;
        let owned_ty = &p.owned_ty;
        // Hook: the presence check of a described argument, before the codec.
        let decode_expr = presence::argument(described, m, p, |decode| {
            emit_param_decode_expr(owned_ty, &p.wire, raw_text(), decode)
        });

        // A default the build reads as JSON (`defaults::applied_default`: the
        // JSON form, and every default of a described wagon, which is the
        // value the file records) is decoded at the owned type, as a supplied
        // argument is, and lent to a borrowed parameter as one is. A wagon
        // without a description evaluates the author's tokens as written, in
        // the place and at the type they have always had: the borrowed type
        // for a borrowed parameter, below, and the parameter's type for any
        // other.
        let applied = crate::defaults::applied_default(p, described.is_some());
        if p.borrow_kind != BorrowKind::NotBorrowed
            && applied.is_none()
            && let Some(default_expr) = p.default.as_ref().and_then(DefaultAttr::rust)
        {
            decode_blocks.push(quote! {
                let #p_ident: ::std::option::Option<#owned_ty> = match ::std::collections::BTreeMap::remove(&mut __args, #p_wire) {
                    ::std::option::Option::Some(__raw) => match #decode_expr {
                        ::std::result::Result::Ok(__t) => ::std::option::Option::Some(__t),
                        ::std::result::Result::Err(
                            ::caravan_rpc::codec::CodecError::InvalidContract(__e)
                            | ::caravan_rpc::codec::CodecError::NoMemory(__e),
                        ) => {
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

            let arg_ident = format_ident!("__caravan_arg_{}", p.rust_name);
            let elided_ty = elide_lifetimes(&p.orig_ty);
            let binding = match p.borrow_kind {
                BorrowKind::Str => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => ::std::string::String::as_str(__owned),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::Slice => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => ::std::vec::Vec::as_slice(__owned),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::OptionDeref => quote! {
                    let #arg_ident: #elided_ty = match &#p_ident {
                        ::std::option::Option::Some(__owned) => ::std::option::Option::as_deref(__owned),
                        ::std::option::Option::None => { #default_expr }
                    };
                },
                BorrowKind::SliceOfStr => {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", p.rust_name);
                    let lent = mapped(
                        quote! { __owned },
                        quote! { ::std::string::String::as_str },
                        quote! { ::std::vec::Vec<_> },
                    );
                    quote! {
                        let #borrowed_ident: ::std::vec::Vec<&str> = match &#p_ident {
                            ::std::option::Option::Some(__owned) => #lent,
                            ::std::option::Option::None => ::std::vec::Vec::new(),
                        };
                        let #arg_ident: #elided_ty = match &#p_ident {
                            ::std::option::Option::Some(_) => ::std::vec::Vec::as_slice(&#borrowed_ident),
                            ::std::option::Option::None => { #default_expr }
                        };
                    }
                }
                BorrowKind::SliceOfByteSlices => {
                    let borrowed_ident = format_ident!("__caravan_{}_borrowed", p.rust_name);
                    let lent = mapped(
                        quote! { __owned },
                        quote! { ::std::vec::Vec::as_slice },
                        quote! { ::std::vec::Vec<_> },
                    );
                    quote! {
                        let #borrowed_ident: ::std::vec::Vec<&[u8]> = match &#p_ident {
                            ::std::option::Option::Some(__owned) => #lent,
                            ::std::option::Option::None => ::std::vec::Vec::new(),
                        };
                        let #arg_ident: #elided_ty = match &#p_ident {
                            ::std::option::Option::Some(_) => ::std::vec::Vec::as_slice(&#borrowed_ident),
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
        let missing_arm = match (p.default.as_ref(), applied) {
            // A default read as JSON is decoded as the argument would be. A
            // described wagon's build has checked that it decodes; should it
            // not (a bare wagon's default is not checked), the call fails as
            // an internal error of the provider rather than unwinding.
            (Some(_), Some(text)) => {
                let decode = emit_param_decode_expr(owned_ty, &p.wire, quote! { #text }, &codec_decode());
                let method_wire = &m.wire_name;
                quote! {
                    match #decode {
                        ::std::result::Result::Ok(__t) => __t,
                        ::std::result::Result::Err(__e) => {
                            return ::caravan_rpc::server::HandlerOutcome::Internal(format!(
                                "the default of parameter {:?} of {} is not a value of its Rust type: {}",
                                #p_wire,
                                #method_wire,
                                __e
                            ));
                        }
                    }
                }
            }
            // Without a description, the author's tokens, unchanged.
            (Some(DefaultAttr::Rust(expr)), None) => quote! { #expr },
            (Some(DefaultAttr::Json(_)), None) => {
                unreachable!("the JSON form is always applied as JSON")
            }
            (None, _) => quote! {
                return ::caravan_rpc::server::HandlerOutcome::BadArgument(
                    format!("missing required parameter {:?}", #p_wire),
                );
            },
        };

        decode_blocks.push(quote! {
            let #p_ident: #owned_ty = match ::std::collections::BTreeMap::remove(&mut __args, #p_wire) {
                ::std::option::Option::Some(__raw) => match #decode_expr {
                    ::std::result::Result::Ok(__t) => __t,
                    ::std::result::Result::Err(
                        ::caravan_rpc::codec::CodecError::InvalidContract(__e)
                        | ::caravan_rpc::codec::CodecError::NoMemory(__e),
                    ) => {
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
            ::std::result::Result::Err(mut __err) => {
                use ::caravan_rpc::errors::{
                    EncodeDisplayWireError as _, EncodeStructuredWireError as _,
                };
                let __rem = (&mut &mut ::caravan_rpc::errors::WireErrorEncoder(&mut __err)).__caravan_encode_wire_error();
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
                        <::std::string::String as ::core::convert::From<&str>>::from("internal server error"),
                    )
                }
            }
        },
    };

    quote! {
        let #handler_ident: ::caravan_rpc::server::MethodHandler = {
            ::std::sync::Arc::new(
                move |mut __args: ::caravan_rpc::server::ArgsMap, __tc: ::caravan_rpc::TraceContext| {
                    ::std::boxed::Box::pin(async move {
                        let __known: &[&str] = &[#(#known_names),*];
                        for __k in ::std::collections::BTreeMap::keys(&__args) {
                            if !<[&str]>::contains(__known, &::std::string::String::as_str(__k)) {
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

pub(crate) fn unraw_ident_string(ident: &Ident) -> String {
    let s = ident.to_string();
    s.strip_prefix("r#").map(str::to_owned).unwrap_or(s)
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

/// The camelCase form of a name (`wire/interface.md` §7): its PascalCase form
/// with the first character as written (`item_2` → `item2`).
fn camel_form(s: &str) -> String {
    let pascal = to_pascal_case(s);
    match (s.chars().find(|c| *c != '_'), pascal.chars().next()) {
        (Some(first), Some(upper)) => format!("{first}{}", &pascal[upper.len_utf8()..]),
        _ => pascal,
    }
}

/// A snake_case name in PascalCase: split at `_`, each part's first character
/// upper-cased (`echo_optional` → `EchoOptional`).
pub(crate) fn to_pascal_case(s: &str) -> String {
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

    /// A wagon without a description applies each `#[default = …]` as the
    /// author's tokens, unchanged, in the arm a call that leaves the argument
    /// out takes: for every shape whose value depends on what the author's
    /// scope means by a name (a string literal, an array, `&[…]`, `vec![…]`,
    /// `b"…"`, `Some(…)`, `None`, nested), owned and borrowed.
    #[test]
    fn a_bare_wagon_applies_each_default_as_written() {
        let cases = [
            ("\"x\"", "String"),
            ("\"x\"", "Box<String>"),
            ("[1, 2]", "Vec<i64>"),
            ("&[1, 2]", "Vec<i64>"),
            ("vec![1, 2]", "Vec<i64>"),
            ("vec![\"a\", \"b\"]", "Vec<String>"),
            ("[\"a\", \"b\"]", "[String; 2]"),
            ("b\"Hi\"", "Vec<u8>"),
            ("vec![72, 105]", "Bytes"),
            ("b\"Hi\"", "caravan_rpc::Bytes"),
            ("Vec::new()", "Bytes"),
            ("Some(\"x\")", "Option<String>"),
            ("Some(vec![1, 2])", "Option<Vec<i64>>"),
            ("Some(Some(3))", "Option<Option<i64>>"),
            ("None", "Option<i64>"),
            ("5", "Box<i64>"),
            ("(3, \"x\")", "(i64, String)"),
            ("[[\"a\"], [\"b\"]]", "Vec<Vec<String>>"),
            ("vec![Some(\"a\"), None]", "Vec<Option<String>>"),
            ("\"x\"", "&str"),
            ("\"x\"", "&String"),
            ("5", "&i64"),
            ("&[1, 2]", "&[i64]"),
            ("[1, 2]", "&[i64]"),
            ("vec![1, 2]", "&[i64]"),
            ("&[\"a\", \"b\"]", "&[&str]"),
            ("b\"Hi\"", "&[u8]"),
            ("vec![72, 105]", "&[u8]"),
            ("Some(\"x\")", "Option<&str>"),
            ("Some(b\"Hi\")", "Option<&[u8]>"),
            ("&[1, 2]", "&Vec<i64>"),
            ("Some(\"x\")", "&Option<String>"),
            // The shape the JSON form was once stored as is the author's
            // expression here, as any other is.
            (
                "core::result::Result::expect(caravan_rpc::codec::from_wire_str(\"[72,105]\"), \"constant byte list\")",
                "Vec<u8>",
            ),
            (
                "::core::result::Result::expect(::caravan_rpc::codec::from_wire_str(\"\\\"x\\\"\"), \"m\")",
                "&str",
            ),
            (
                "(core::result::Result::expect(caravan_rpc::codec::from_wire_str(\"3\"), \"m\"))",
                "i64",
            ),
        ];
        for (form, ty) in cases {
            let default: syn::Expr = syn::parse_str(form).unwrap();
            let ty: Type = syn::parse_str(ty).unwrap();
            let item: ItemTrait = syn::parse_quote! {
                pub trait Bare: Send + Sync {
                    fn m(&self, #[default = #default] p: #ty) -> Result<(), RpcError>;
                }
            };
            let args = crate::args::parse_wagon_args(TokenStream2::new()).unwrap();
            let out = expand(args, item)
                .unwrap_or_else(|e| panic!("{form} for {}: {e}", quote! { #ty }))
                .to_string();
            let arm = format!(
                ":: std :: option :: Option :: None => {{ {} }}",
                quote! { #default }
            );
            assert!(
                out.contains(&arm),
                "{form} for {}: the expansion does not hold `{arm}`",
                quote! { #ty }
            );
            // The default is applied once, and nothing is decoded in its place.
            assert_eq!(out.matches(&arm).count(), 1, "{form} for {}", quote! { #ty });
            assert!(!out.contains("the default of parameter"), "{form} for {}", quote! { #ty });
        }
    }
}
