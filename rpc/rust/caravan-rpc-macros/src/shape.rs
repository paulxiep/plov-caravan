//! `#[derive(WireShape)]`: a struct's or an enum's wire shape, for the checks
//! of a described wagon.
//!
//! The derive implements `caravan_rpc::__macro_support::shape::WireType` for
//! the type: its name in the description, its immediate fields' wire names and
//! presence (or its values), and, for field `I`, the field's Rust type as
//! `<T as Field<I>>::Ty`. It reads Serde's attributes so that what it states is
//! what Serde writes, and refuses the attributes that would make the two
//! differ or that change the value's shape on the wire.
//!
//! Field rules: a field must be present unless it has `#[serde(default)]`,
//! which is allowed only on an `Option<T>` field (absent means null), with
//! `skip_serializing_if = "Option::is_none"` allowed beside it. A `Vec<u8>`
//! field travels as bytes only with
//! `#[serde(with = "caravan_rpc::codec::base64_bytes")]` (and an
//! `Option<Vec<u8>>` field with `option_base64_bytes`), named by that full
//! path; the field's type is then `caravan_rpc::Bytes` to the checks. Any other
//! `Vec<u8>` a field holds (in a list, a map or a `Box`, or behind a type alias
//! the derive cannot see through) is refused through the field's type
//! (`WireType::RAW_BYTES`): Serde writes it as a list of integers.
//!
//! Names: a field's wire name is its `#[serde(rename = "…")]`, or its Rust name
//! under the container's `rename_all`; an enum value likewise. The type's name
//! in the description is its Rust name, or `#[wire(name = "…")]` on the type
//! for a name Rust cannot spell (`Self`).

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::{quote, quote_spanned};
use syn::spanned::Spanned;
use syn::{Attribute, Data, DeriveInput, Fields, GenericArgument, LitStr, PathArguments, Type};

use crate::args;
use crate::expand::unraw_ident_string;
use crate::export;

/// Expand `#[derive(WireShape)]`. A refused type still gets a shape, of the
/// absent kind, which every check passes: the refusal is the one error the
/// author sees, not a second one at each signature that names the type.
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
            let sdk = quote! { ::caravan_rpc::__macro_support::shape };
            // The refused type still describes itself, as a refusal, so that
            // the refusal above is the one error the author sees.
            let describe = export::describe_refused(&ident);
            quote! {
                #error
                const _: () = {
                    impl #sdk::WireType for #ident {
                        const KIND: #sdk::Kind = #sdk::Kind::Absent;
                        type Elem = #sdk::Absent;
                        type NonNull = #sdk::Absent;
                        type OrElse<R: ?Sized> = R;
                    }
                    #describe
                };
            }
        }
    }
}

fn derive(input: DeriveInput) -> syn::Result<TokenStream2> {
    if !input.generics.params.is_empty() {
        return Err(syn::Error::new_spanned(
            &input.generics,
            "WireShape: a generic type is refused: a description names one concrete type",
        ));
    }
    let ident = &input.ident;
    let rust_name = unraw_ident_string(ident);
    let wire_name = match args::wire_name(&input.attrs)? {
        Some(lit) => {
            if !args::is_type_name(&lit.value()) {
                return Err(syn::Error::new_spanned(
                    lit,
                    "WireShape: #[wire(name = ...)] on a type must match ^[A-Z][A-Za-z0-9]*$",
                ));
            }
            lit.value()
        }
        None => {
            if !args::is_type_name(&rust_name) {
                return Err(syn::Error::new_spanned(
                    ident,
                    "WireShape: a type's name in a description must match ^[A-Z][A-Za-z0-9]*$, and #[wire(name = \"...\")] on the type gives it another",
                ));
            }
            rust_name.clone()
        }
    };
    let container = container_attrs(&input.attrs)?;
    let sdk = quote! { ::caravan_rpc::__macro_support::shape };

    // `describe`: the type's `Describe` implementation, which an export uses
    // to write it into a description, from the same wire names and
    // required-or-omittable decisions as its shape.
    let is_struct = matches!(input.data, Data::Struct(_));
    let (form, field_impls, describe) = match &input.data {
        Data::Struct(data) => {
            let Fields::Named(named) = &data.fields else {
                return Err(syn::Error::new_spanned(
                    ident,
                    "WireShape: a struct needs named fields: a description's struct is a JSON object",
                ));
            };
            let mut infos = Vec::new();
            let mut impls = Vec::new();
            let mut seen: Vec<String> = Vec::new();
            let mut described: Vec<(String, Type, bool)> = Vec::new();
            for (i, field) in named.named.iter().enumerate() {
                let field_ident = field.ident.as_ref().expect("named field");
                let rust = unraw_ident_string(field_ident);
                if let Some(attr) = field.attrs.iter().find(|a| args::is_wire_attr(a)) {
                    return Err(syn::Error::new_spanned(
                        attr,
                        "WireShape: a field's wire name is Serde's, given by #[serde(rename = \"...\")]; #[wire(name = ...)] has no meaning on a field",
                    ));
                }
                let attrs = field_attrs(&field.attrs)?;
                let wire = match &attrs.rename {
                    Some(name) => name.clone(),
                    None => match &container.rename_all {
                        Some(rule) => rename_field(rule, &rust),
                        None => rust.clone(),
                    },
                };
                if !args::is_member_name(&wire) {
                    return Err(syn::Error::new_spanned(
                        field_ident,
                        format!(
                            "WireShape: field `{rust}` has the wire name {wire:?}, which does not match ^[a-z][a-z0-9_]*$"
                        ),
                    ));
                }
                if seen.contains(&wire) {
                    return Err(syn::Error::new_spanned(
                        field_ident,
                        format!("WireShape: two fields have the wire name {wire:?}"),
                    ));
                }
                seen.push(wire.clone());
                let adapter = check_field(&rust, &field.ty, &attrs)?;
                let required = !attrs.default;
                described.push((wire.clone(), field.ty.clone(), required));
                infos.push(quote! {
                    #sdk::FieldInfo { wire: #wire, rust: #rust, required: #required }
                });
                let ty = &field.ty;
                // The field's type as Serde writes it: a `Vec<u8>` under the
                // SDK's base64 adapter is bytes, as `caravan_rpc::Bytes` is.
                let wire_ty = match adapter {
                    Adapter::None => quote! { #ty },
                    Adapter::Bytes => quote! { ::caravan_rpc::Bytes },
                    Adapter::OptionBytes => {
                        quote! { ::core::option::Option<::caravan_rpc::Bytes> }
                    }
                };
                // Spanned at the field's type: when that type is less visible
                // than this one, rustc's "private type in public interface"
                // error points at the field rather than at the derive.
                impls.push(quote_spanned! {ty.span()=>
                    impl #sdk::Field<#i> for #ident {
                        type Ty = #wire_ty;
                    }
                });
                // A `Vec<u8>` the derive cannot see (inside a list, a map or a
                // `Box`, or behind a type alias) is refused through its type.
                let place = format!("WireShape: field `{rust}` of `{rust_name}`");
                impls.push(raise_bytes(ty.span(), &wire_ty, &place, FIELD_ADVICE));
            }
            let fields: Vec<export::DescribedField<'_>> = described
                .iter()
                .map(|(wire, ty, required)| export::DescribedField {
                    wire,
                    ty,
                    required: *required,
                })
                .collect();
            let describe = export::describe_struct(ident, &fields);
            // The presence graph: this struct's own `static`, whose fields
            // refer to their types' graphs through a function's address
            // (`Node::Defer`). Evaluating the static evaluates no field
            // type's graph, so a recursive type is no cycle for the compiler,
            // and nothing walks a field type's nesting here.
            let presence = quote! { ::caravan_rpc::__macro_support::presence };
            let entries = described.iter().map(|(wire, ty, required)| {
                quote_spanned! {ty.span()=>
                    #presence::Field {
                        wire: #wire,
                        required: #required,
                        value: ::core::option::Option::Some(
                            &#presence::Node::Defer(<#ty as #sdk::WireType>::presence),
                        ),
                    }
                }
            });
            impls.push(quote! {
                static __CARAVAN_PRESENCE_STRUCT: #presence::Struct = #presence::Struct {
                    name: #wire_name,
                    fields: &[#(#entries),*],
                };
                static __CARAVAN_PRESENCE: #presence::Node =
                    #presence::Node::Struct(&__CARAVAN_PRESENCE_STRUCT);
            });
            (
                quote! { #sdk::Form::Struct(&[#(#infos),*]) },
                impls,
                describe,
            )
        }
        Data::Enum(data) => {
            if data.variants.is_empty() {
                return Err(syn::Error::new_spanned(
                    ident,
                    "WireShape: an enum needs at least one value",
                ));
            }
            let mut infos = Vec::new();
            let mut seen: Vec<String> = Vec::new();
            for variant in &data.variants {
                let rust = unraw_ident_string(&variant.ident);
                if !matches!(variant.fields, Fields::Unit) {
                    return Err(syn::Error::new_spanned(
                        variant,
                        "WireShape: an enum's variants must be unit variants: a description's enum is a set of strings",
                    ));
                }
                if let Some(attr) = variant.attrs.iter().find(|a| args::is_wire_attr(a)) {
                    return Err(syn::Error::new_spanned(
                        attr,
                        "WireShape: an enum value is Serde's, given by #[serde(rename = \"...\")]; #[wire(name = ...)] has no meaning on a value",
                    ));
                }
                let attrs = variant_attrs(&variant.attrs)?;
                let wire = match attrs {
                    Some(name) => name,
                    None => match &container.rename_all {
                        Some(rule) => rename_variant(rule, &rust),
                        None => rust.clone(),
                    },
                };
                if seen.contains(&wire) {
                    return Err(syn::Error::new_spanned(
                        variant,
                        format!("WireShape: two variants have the wire value {wire:?}"),
                    ));
                }
                seen.push(wire.clone());
                infos.push(quote! {
                    #sdk::VariantInfo { wire: #wire, rust: #rust }
                });
            }
            let describe = export::describe_enum(ident, &seen);
            (
                quote! { #sdk::Form::Enum(&[#(#infos),*]) },
                Vec::new(),
                describe,
            )
        }
        Data::Union(_) => {
            return Err(syn::Error::new_spanned(
                ident,
                "WireShape: a union has no wire shape",
            ));
        }
    };

    // An enum holds no struct: its graph is the default leaf.
    let presence = if is_struct {
        quote! { const PRESENCE: &'static ::caravan_rpc::__macro_support::presence::Node = &__CARAVAN_PRESENCE; }
    } else {
        quote! {}
    };
    Ok(quote! {
        const _: () = {
            impl #sdk::WireType for #ident {
                const KIND: #sdk::Kind = #sdk::Kind::Named;
                const NAME: &'static str = #wire_name;
                const RUST_NAME: &'static str = #rust_name;
                const FORM: #sdk::Form = #form;
                #presence
                type Elem = #sdk::Absent;
                type NonNull = Self;
                type OrElse<R: ?Sized> = Self;
            }
            #(#field_impls)*
            #describe
        };
    })
}

/// What a container's `#[serde(...)]` says that matters here.
struct Container {
    rename_all: Option<LitStr>,
}

fn container_attrs(attrs: &[Attribute]) -> syn::Result<Container> {
    let mut out = Container { rename_all: None };
    for attr in attrs.iter().filter(|a| a.path().is_ident("serde")) {
        attr.parse_nested_meta(|meta| {
            let key = path_name(&meta.path);
            match key.as_str() {
                "rename_all" => {
                    let lit = one_name(&meta, "rename_all")?;
                    rename_rule_known(&lit)?;
                    out.rename_all = Some(lit);
                    Ok(())
                }
                // No effect on the wire: the codec closes every struct, and
                // a container's own name is not written.
                "deny_unknown_fields" => Ok(()),
                "rename" | "crate" | "bound" | "expecting" => skip_value(&meta),
                "default" => Err(meta.error(
                    "WireShape: a container #[serde(default)] is refused: a field may be absent only where it is an Option<T> with #[serde(default)] of its own (absent means null)",
                )),
                other => Err(meta.error(format!(
                    "WireShape: #[serde({other})] changes the value's shape on the wire, so it is refused on a type a description names"
                ))),
            }
        })?;
    }
    Ok(out)
}

/// What a field's `#[serde(...)]` says that matters here.
#[derive(Default)]
struct FieldAttrs {
    rename: Option<String>,
    default: bool,
    skip_if_none: bool,
    with: Option<(String, Span)>,
}

fn field_attrs(attrs: &[Attribute]) -> syn::Result<FieldAttrs> {
    let mut out = FieldAttrs::default();
    for attr in attrs.iter().filter(|a| a.path().is_ident("serde")) {
        attr.parse_nested_meta(|meta| {
            let key = path_name(&meta.path);
            match key.as_str() {
                "rename" => {
                    out.rename = Some(one_name(&meta, "rename")?.value());
                    Ok(())
                }
                "default" => {
                    if meta.input.peek(syn::Token![=]) {
                        return Err(meta.error(
                            "WireShape: #[serde(default = \"...\")] is refused: an absent field means null, it has no other default",
                        ));
                    }
                    out.default = true;
                    Ok(())
                }
                "skip_serializing_if" => {
                    let lit: LitStr = meta.value()?.parse()?;
                    let path = lit.value().replace(' ', "");
                    let path = path.strip_prefix("::").unwrap_or(&path);
                    if path != "Option::is_none" && path != "std::option::Option::is_none" && path != "core::option::Option::is_none" {
                        return Err(syn::Error::new_spanned(
                            lit,
                            "WireShape: only #[serde(default, skip_serializing_if = \"Option::is_none\")] on an Option<T> field leaves the wire meaning unchanged",
                        ));
                    }
                    out.skip_if_none = true;
                    Ok(())
                }
                "with" => {
                    let lit: LitStr = meta.value()?.parse()?;
                    out.with = Some((lit.value().replace(' ', ""), lit.span()));
                    Ok(())
                }
                other => Err(meta.error(format!(
                    "WireShape: #[serde({other})] on a field changes or hides it on the wire, so it is refused on a type a description names"
                ))),
            }
        })?;
    }
    Ok(out)
}

/// A variant's `#[serde(rename = "…")]`, refusing every other attribute.
fn variant_attrs(attrs: &[Attribute]) -> syn::Result<Option<String>> {
    let mut rename = None;
    for attr in attrs.iter().filter(|a| a.path().is_ident("serde")) {
        attr.parse_nested_meta(|meta| {
            let key = path_name(&meta.path);
            if key == "rename" {
                rename = Some(one_name(&meta, "rename")?.value());
                Ok(())
            } else {
                Err(meta.error(format!(
                    "WireShape: #[serde({key})] on an enum value changes the values on the wire, so it is refused on a type a description names"
                )))
            }
        })?;
    }
    Ok(rename)
}

/// Which of the SDK's base64 adapters a field has.
enum Adapter {
    None,
    /// `base64_bytes` on a `Vec<u8>`.
    Bytes,
    /// `option_base64_bytes` on an `Option<Vec<u8>>`.
    OptionBytes,
}

/// What an author is told to write instead of a `Vec<u8>` in a struct field.
/// The SDK's base64 adapter is accepted only on a field written `Vec<u8>` or
/// `Option<Vec<u8>>`, which is checked before this one: a `Vec<u8>` found
/// here is one the derive cannot see, so the adapter would be refused there.
const FIELD_ADVICE: &str = "write `caravan_rpc::Bytes` there";

/// A `const` item that stops the build when `ty`, at `place`, holds a
/// `Vec<u8>` Serde would write as a list of integers
/// (`WireType::RAW_BYTES`), with a message that names `place` and ends with
/// `advice`.
pub(crate) fn raise_bytes(span: Span, ty: &TokenStream2, place: &str, advice: &str) -> TokenStream2 {
    let sdk = quote! { ::caravan_rpc::__macro_support };
    quote_spanned! {span=>
        const _: () = match #sdk::check::serde_bytes::<#ty>(#place, #advice) {
            ::core::result::Result::Ok(()) => (),
            ::core::result::Result::Err(__caravan_msg) => {
                ::core::panic!("{}", #sdk::check::Msg::as_str(&__caravan_msg))
            }
        };
    }
}

/// The field rules that depend on its type, and which base64 adapter the
/// field has.
fn check_field(rust: &str, ty: &Type, attrs: &FieldAttrs) -> syn::Result<Adapter> {
    let option_inner = unwrap_one("Option", ty);
    if attrs.default && option_inner.is_none() {
        return Err(syn::Error::new_spanned(
            ty,
            format!(
                "WireShape: #[serde(default)] on `{rust}` is refused: only an Option<T> field may be absent (absent means null)"
            ),
        ));
    }
    if attrs.skip_if_none && !attrs.default {
        return Err(syn::Error::new_spanned(
            ty,
            format!(
                "WireShape: skip_serializing_if on `{rust}` is refused: a field left off the wire must be one that may be absent, #[serde(default, skip_serializing_if = \"Option::is_none\")] on an Option<T>"
            ),
        ));
    }
    let bytes = is_vec_u8(ty);
    let option_bytes = option_inner.is_some_and(is_vec_u8);
    // Only the SDK's adapters, named by their full path: a module of another
    // name could write the bytes as anything.
    let with = attrs.with.as_ref().map(|(p, _)| p.as_str());
    let with_tail = with.map(|p| {
        match p.strip_prefix("::").unwrap_or(p).strip_prefix("caravan_rpc::codec::") {
            Some(tail @ ("base64_bytes" | "option_base64_bytes")) => tail,
            _ => "",
        }
    });
    match (bytes, option_bytes, with_tail) {
        (true, _, Some("base64_bytes")) => Ok(Adapter::Bytes),
        (_, true, Some("option_base64_bytes")) => Ok(Adapter::OptionBytes),
        (true, _, _) => Err(syn::Error::new_spanned(
            ty,
            format!(
                "WireShape: `{rust}` is Vec<u8>, which Serde writes as a list of integers; write `#[serde(with = \"caravan_rpc::codec::base64_bytes\")]` on it, with that full path, or `caravan_rpc::Bytes` as its type, to send bytes"
            ),
        )),
        (_, true, _) => Err(syn::Error::new_spanned(
            ty,
            format!(
                "WireShape: `{rust}` is Option<Vec<u8>>, which Serde writes as a list of integers; write `#[serde(with = \"caravan_rpc::codec::option_base64_bytes\")]` on it, with that full path, or `Option<caravan_rpc::Bytes>` as its type, to send bytes"
            ),
        )),
        (false, false, Some(_)) => {
            let span = attrs
                .with
                .as_ref()
                .map(|(_, s)| *s)
                .unwrap_or_else(|| ty.span());
            Err(syn::Error::new(
                span,
                "WireShape: #[serde(with = ...)] is refused except for the SDK's base64 adapters on a field whose type is written `Vec<u8>` or `Option<Vec<u8>>` (not through a type alias, which the derive cannot see into)",
            ))
        }
        (false, false, None) => Ok(Adapter::None),
    }
}

/// `T` in `Name<T>`, for the last path segment `Name`.
fn unwrap_one<'a>(name: &str, ty: &'a Type) -> Option<&'a Type> {
    if let Type::Path(p) = ty
        && p.qself.is_none()
        && let Some(last) = p.path.segments.last()
        && last.ident == name
        && let PathArguments::AngleBracketed(args) = &last.arguments
        && args.args.len() == 1
        && let Some(GenericArgument::Type(inner)) = args.args.first()
    {
        return Some(inner);
    }
    None
}

/// Whether `ty` is written as a `Vec` of `u8`, the primitive spelled `u8` or
/// by its path (`core::primitive::u8`, `std::primitive::u8`, rooted or not).
fn is_vec_u8(ty: &Type) -> bool {
    let Some(Type::Path(p)) = unwrap_one("Vec", ty) else {
        return false;
    };
    if p.qself.is_some() {
        return false;
    }
    let names: Vec<String> = p.path.segments.iter().map(|s| s.ident.to_string()).collect();
    let plain = p.path.segments.iter().all(|s| s.arguments.is_empty());
    plain
        && match names.iter().map(String::as_str).collect::<Vec<_>>()[..] {
            ["u8"] => p.path.leading_colon.is_none(),
            ["core" | "std", "primitive", "u8"] => true,
            _ => false,
        }
}

fn path_name(path: &syn::Path) -> String {
    path.segments
        .iter()
        .map(|s| s.ident.to_string())
        .collect::<Vec<_>>()
        .join("::")
}

/// `key = "x"`, or `key(serialize = "x", deserialize = "x")` with both equal.
fn one_name(meta: &syn::meta::ParseNestedMeta<'_>, key: &str) -> syn::Result<LitStr> {
    if meta.input.peek(syn::Token![=]) {
        return meta.value()?.parse();
    }
    let mut ser: Option<LitStr> = None;
    let mut de: Option<LitStr> = None;
    meta.parse_nested_meta(|inner| {
        if inner.path.is_ident("serialize") {
            ser = Some(inner.value()?.parse()?);
            Ok(())
        } else if inner.path.is_ident("deserialize") {
            de = Some(inner.value()?.parse()?);
            Ok(())
        } else {
            Err(inner.error("expected serialize or deserialize"))
        }
    })?;
    match (ser, de) {
        (Some(s), Some(d)) if s.value() == d.value() => Ok(s),
        _ => Err(meta.error(format!(
            "WireShape: #[serde({key}(...))] must give one name for both directions: a description has one name"
        ))),
    }
}

/// Consume `= value` or `(...)` after a key whose value does not matter here.
fn skip_value(meta: &syn::meta::ParseNestedMeta<'_>) -> syn::Result<()> {
    if meta.input.peek(syn::Token![=]) {
        let _: syn::Expr = meta.value()?.parse()?;
    } else if meta.input.peek(syn::token::Paren) {
        meta.parse_nested_meta(|inner| skip_value(&inner))?;
    }
    Ok(())
}

const RULES: [&str; 8] = [
    "lowercase",
    "UPPERCASE",
    "PascalCase",
    "camelCase",
    "snake_case",
    "SCREAMING_SNAKE_CASE",
    "kebab-case",
    "SCREAMING-KEBAB-CASE",
];

fn rename_rule_known(lit: &LitStr) -> syn::Result<()> {
    if RULES.contains(&lit.value().as_str()) {
        Ok(())
    } else {
        Err(syn::Error::new_spanned(
            lit,
            format!(
                "unknown rename_all rule; expected one of {}",
                RULES.join(", ")
            ),
        ))
    }
}

/// A field's name under `rename_all`, as Serde computes it from a snake_case
/// Rust name.
fn rename_field(rule: &LitStr, field: &str) -> String {
    let pascal = || {
        let mut out = String::new();
        let mut capitalize = true;
        for ch in field.chars() {
            if ch == '_' {
                capitalize = true;
            } else if capitalize {
                out.push(ch.to_ascii_uppercase());
                capitalize = false;
            } else {
                out.push(ch);
            }
        }
        out
    };
    match rule.value().as_str() {
        "UPPERCASE" | "SCREAMING_SNAKE_CASE" => field.to_ascii_uppercase(),
        "PascalCase" => pascal(),
        "camelCase" => {
            let p = pascal();
            let mut chars = p.chars();
            match chars.next() {
                Some(first) => first.to_ascii_lowercase().to_string() + chars.as_str(),
                None => p,
            }
        }
        "kebab-case" => field.replace('_', "-"),
        "SCREAMING-KEBAB-CASE" => field.to_ascii_uppercase().replace('_', "-"),
        _ => field.to_string(),
    }
}

/// A variant's name under `rename_all`, as Serde computes it from a
/// PascalCase Rust name.
fn rename_variant(rule: &LitStr, variant: &str) -> String {
    let snake = || {
        let mut out = String::new();
        for (i, ch) in variant.char_indices() {
            if i > 0 && ch.is_uppercase() {
                out.push('_');
            }
            out.push(ch.to_ascii_lowercase());
        }
        out
    };
    match rule.value().as_str() {
        "lowercase" => variant.to_ascii_lowercase(),
        "UPPERCASE" => variant.to_ascii_uppercase(),
        "camelCase" => {
            let mut chars = variant.chars();
            match chars.next() {
                Some(first) => first.to_ascii_lowercase().to_string() + chars.as_str(),
                None => variant.to_string(),
            }
        }
        "snake_case" => snake(),
        "SCREAMING_SNAKE_CASE" => snake().to_ascii_uppercase(),
        "kebab-case" => snake().replace('_', "-"),
        "SCREAMING-KEBAB-CASE" => snake().to_ascii_uppercase().replace('_', "-"),
        _ => variant.to_string(),
    }
}
