//! A parameter's default written in Rust, as a JSON value.
//!
//! A described wagon's optional parameter has two defaults: the description's
//! (a JSON value) and the Rust expression the provider applies when a caller
//! leaves the argument out. [`compare`] decides at build time whether they are
//! the same value; [`param_json`] gives the exporter the JSON value of the Rust
//! expression; [`rust_form`] gives a generator the Rust form of a JSON default.
//!
//! The Rust forms accepted (after `#[default = …]`):
//!
//! | Form | JSON value |
//! |---|---|
//! | `true`, `false` | boolean |
//! | `3`, `-3`, `3u8`, `b'H'` | integer token (for a float, the number) |
//! | `0.5`, `-0.5`, `1e3`, `2.0`, `2f64` | number, finite, no integer token |
//! | `"x"`, `"x".to_string()`, `"x".to_owned()`, `"x".into()`, `String::from("x")`, `String::new()` | string |
//! | `None` | `null` |
//! | `Some(<form>)` | the form's value: the wire does not tell `Some(x)` from `x` |
//! | `Vec::new()`, `vec![<form>, …]`, `[<form>, …]`, `&[<form>, …]` | list |
//! | `HashMap::new()`, `BTreeMap::new()` | empty map |
//! | `Vec::new()`, `vec![<byte>, …]`, `b"…"` for a `Vec<u8>` or `caravan_rpc::Bytes` parameter | bytes, as padded base64 |
//! | `#[default(json = "<JSON>")]` | the JSON value, for any other value (a struct, an enum value, a map, bytes) |
//!
//! The forms are read as written, never evaluated. The values are compared
//! as JSON values, not as text. A number is the IEEE-754 double it denotes,
//! so Rust's `2.0` is the file's `2`, and so is `#[default(json = "2.0")]`:
//! JSON spells a number many ways, and any of them is read here, as written.
//! An object's members are compared without regard to order.
//!
//! Each form also claims something of the Rust type at its place
//! ([`Claim`]): a suffix names the type, a negated integer needs a signed
//! one, a string form a string, `HashMap::new()` a map, each `Some` one
//! `Option`. Whether each claim holds, and whether each number is a value of
//! the Rust type that receives it (a `u8` cannot hold `300`, an integer type
//! holds only an integer token within ±(2^53 − 1), an `f32` cannot hold `0.1`
//! exactly, and no float may default to negative zero, which a file cannot
//! state) is decided by the types in `check::default_checks`, which an
//! ordinary build and an export both apply; a reader that does not know the
//! type cannot decide it. The token kind is the form's ([`Token`]): a Rust
//! float literal is no integer token, `-0.0` included; `-0` is the integer 0.

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::quote;
use syn::parse::Parser as _;
use syn::punctuated::Punctuated;
use syn::spanned::Spanned;
use syn::{Expr, ExprLit, Lit, LitStr, Token, Type, UnOp};

use crate::description::model::{self, Json, Kind, Number, Token};
use crate::expand::ParamSpec;

/// The largest integer the wire carries, 2^53 − 1.
const MAX_SAFE: i64 = 9_007_199_254_740_991;

/// JSON in `#[default(json = "…")]` nests at most this deep.
const MAX_JSON_DEPTH: usize = 100;

/// The forms the check reads, for a default it does not read.
pub(crate) const FORMS: &str = "a literal (`3`, `-3`, `0.5`, `true`, `\"x\"`), `None`, `Some(<form>)`, `\"x\".to_string()`, `\"x\".to_owned()`, `\"x\".into()`, `String::from(\"x\")`, `String::new()`, `Vec::new()`, `HashMap::new()`, `BTreeMap::new()`, `vec![<form>, ...]`, an array `[<form>, ...]` or `&[<form>, ...]`, `b\"...\"` for bytes, or `#[default(json = \"<JSON>\")]` for any other value (a struct, an enum value, a map, bytes)";

/// Why a default is not accepted, and where.
pub(crate) struct Refusal {
    pub(crate) span: Span,
    pub(crate) message: String,
}

impl Refusal {
    fn new(span: Span, message: impl Into<String>) -> Self {
        Refusal {
            span,
            message: message.into(),
        }
    }
}

// ---------------------------------------------------------------------------
// The comparison
// ---------------------------------------------------------------------------

/// Compare `param`'s Rust default with `json`, the default the description
/// states at `at` (such as `methods.charge.params.limit`) in `file`. The error
/// names the file, the place, the parameter and both values.
pub(crate) fn compare(
    file: &str,
    at: &str,
    param: &ParamSpec,
    json: &Json,
    described: (&model::Description, &model::Type),
) -> syn::Result<()> {
    let Some(written) = &param.default else {
        return Ok(());
    };
    let readings = read_default(written, Some(&param.orig_ty)).map_err(|r| {
        syn::Error::new(
            r.span,
            format!(
                "{file}: {at}: the default of parameter `{}` cannot be compared with the description: {}",
                param.rust_name, r.message
            ),
        )
    })?;
    // A default with two readings (a list form at a type written `Bytes`)
    // is the file's value when either reading is: the file settles which,
    // and the checks of the reading the type's kind selects find the type
    // to be what the file states.
    if readings.each().any(|(rust, _)| same(rust, json)) {
        return Ok(());
    }
    let (description, schema) = described;
    // Neither is: what is told is told of the reading whose bytes stand
    // where the file states bytes.
    let bytes_where_file_states = |claims: &[Claimed], of: fn(&Claim) -> bool| {
        claims
            .iter()
            .filter(|c| of(&c.claim))
            .all(|c| matches!(kind_at(schema, &c.at), Some(Kind::Bytes)))
    };
    let (rust, claims) = match &readings.as_list {
        Some((as_list, _))
            if !bytes_where_file_states(&readings.first.1, |c| {
                matches!(c, Claim::NamedBytes { .. } | Claim::NotBytes { .. })
            }) =>
        {
            as_list
        }
        _ => &readings.first,
    };
    // A list read as bytes where the file states bytes, refused for a value
    // that is no byte: the typed check tells which byte, and why.
    if claims.iter().any(|c| matches!(c.claim, Claim::NotBytes { .. })) {
        return Ok(());
    }
    // A byte string at a type the build cannot see into is bytes where the
    // type is, as the typed check finds; where the file states bytes at its
    // place, its value is compared, and elsewhere the typed check says what
    // the type takes.
    if !bytes_where_file_states(claims, |c| {
        matches!(c, Claim::ByteString { .. } | Claim::NamedBytes { .. })
    }) {
        return Ok(());
    }
    // A default that is no value of the described type is told why, as an
    // export would tell it, rather than only that it differs from the file.
    if let Some(why) = description.unfit(&rust, schema) {
        return Err(syn::Error::new_spanned(
            written,
            format!(
                "{file}: {at}: the default of parameter `{}` is not a value of the parameter's type: {why}",
                param.rust_name
            ),
        ));
    }
    Err(syn::Error::new_spanned(
        written,
        format!(
            "{file}: {at} has the default {} in the file, but parameter `{}` defaults to {} in Rust ({})",
            shown(json),
            param.rust_name,
            shown(&rust),
            written.shown(),
        ),
    ))
}

/// The kind a file's type states at a place of a default, the indices of
/// the lists stepped into (a claim's `at`); `None` past what is no list.
fn kind_at<'t>(schema: &'t model::Type, at: &[usize]) -> Option<&'t Kind> {
    let mut ty = schema;
    for _ in at {
        match &ty.kind {
            Kind::List(elem) => ty = elem,
            _ => return None,
        }
    }
    Some(&ty.kind)
}

/// A parameter's default as its author wrote it: which attribute, and what it
/// holds. The parser of the parameter's attributes records it, and every
/// reader of the default (the handler, the checks, the export, the call
/// builders) asks this, never the shape of an expression: whatever an author
/// writes in `#[default = …]` is that expression, however it is spelled.
pub(crate) enum DefaultAttr {
    /// `#[default = <expr>]`: the author's expression.
    Rust(Expr),
    /// `#[default(json = "<JSON>")]`: the JSON text, checked to be JSON the
    /// wire carries when the attribute is parsed ([`json_attr`]).
    Json(LitStr),
}

impl DefaultAttr {
    /// The expression of `#[default = <expr>]`; `None` for the JSON form.
    pub(crate) fn rust(&self) -> Option<&Expr> {
        match self {
            DefaultAttr::Rust(expr) => Some(expr),
            DefaultAttr::Json(_) => None,
        }
    }

    /// The default as a message shows it: `` `<expr>` `` or
    /// `#[default(json = "<JSON>")]`.
    fn shown(&self) -> String {
        match self {
            DefaultAttr::Rust(expr) => format!("`{}`", expr_text(expr)),
            DefaultAttr::Json(lit) => format!("#[default(json = {:?})]", lit.value()),
        }
    }
}

/// An error spans what the author wrote: the expression, or the JSON text.
impl quote::ToTokens for DefaultAttr {
    fn to_tokens(&self, tokens: &mut TokenStream2) {
        match self {
            DefaultAttr::Rust(expr) => expr.to_tokens(tokens),
            DefaultAttr::Json(lit) => lit.to_tokens(tokens),
        }
    }
}

/// The readings of a default: its JSON value, and the claims its Rust forms
/// make. The JSON form claims nothing of the Rust type, which its value is
/// decoded as, and has one reading.
fn read_default(default: &DefaultAttr, ty: Option<&Type>) -> Result<Readings, Refusal> {
    match default {
        DefaultAttr::Rust(expr) => read_readings(expr, ty),
        DefaultAttr::Json(lit) => parse_json(&lit.value())
            .map(|json| Readings::one((json, Vec::new())))
            .map_err(|e| Refusal::new(lit.span(), format!("invalid JSON: {e}"))),
    }
}

/// The readings of `param`'s default, for the checks of an ordinary build
/// and of an export, and for the value an export records.
pub(crate) fn param_read(param: &ParamSpec) -> Option<syn::Result<Readings>> {
    let written = param.default.as_ref()?;
    Some(read_default(written, Some(&param.orig_ty)).map_err(|r| {
        syn::Error::new(
            r.span,
            format!(
                "the default of parameter `{}` cannot be written to a description: {}",
                param.rust_name, r.message
            ),
        )
    }))
}

/// The tokens of an `Option<serde_json::Value>`: the JSON value of `param`'s
/// Rust default, for the exporter to record, or `None` for a required
/// parameter. A default the check cannot read is a build error here, as it is
/// in [`compare`].
pub(crate) fn exported_default(param: &ParamSpec) -> syn::Result<TokenStream2> {
    let readings = match param_read(param) {
        None => return Ok(quote! { ::core::option::Option::None }),
        Some(readings) => readings?,
    };
    let text = |json: &Json| {
        let text = json_text(json);
        quote! { #text }
    };
    let chosen = readings.choose(text(&readings.first.0), || {
        text(&readings.as_list.as_ref().expect("a second reading").0.0)
    });
    let value = quote! { ::caravan_rpc::__macro_support::serde_json::Value };
    Ok(quote! {
        ::core::option::Option::Some(::core::result::Result::expect(
            ::caravan_rpc::__macro_support::serde_json::from_str::<#value>(#chosen),
            "the text of a default is JSON",
        ))
    })
}

/// Whether two JSON values are the same value: numbers by value, strings by
/// their characters, lists in order, objects by member without regard to order.
pub(crate) fn same(a: &Json, b: &Json) -> bool {
    match (a, b) {
        (Json::Null, Json::Null) => true,
        (Json::Bool(x), Json::Bool(y)) => x == y,
        (Json::Number(x), Json::Number(y)) => x.value() == y.value(),
        (Json::String(x), Json::String(y)) => x == y,
        (Json::Array(x), Json::Array(y)) => {
            x.len() == y.len() && x.iter().zip(y).all(|(x, y)| same(x, y))
        }
        (Json::Object(x), Json::Object(y)) => {
            x.len() == y.len()
                && x.iter()
                    .all(|(k, v)| y.iter().any(|(k2, v2)| k == k2 && same(v, v2)))
        }
        _ => false,
    }
}

/// An expression as a message shows it: the source text, where the compiler
/// gives the whole of it, and otherwise its tokens, spaced as Rust is
/// written ([`tidy`]).
pub(crate) fn expr_text(expr: &Expr) -> String {
    let tokens = quote! { #expr };
    if let Some(source) = expr.span().source_text()
        && source
            .parse::<TokenStream2>()
            .is_ok_and(|parsed| parsed.to_string() == tokens.to_string())
    {
        return source;
    }
    tidy(tokens)
}

/// Tokens as text spaced as Rust is usually written: no space around `::`,
/// `.`, generic brackets or a unary `-` or `&`, none inside brackets, one after
/// a comma, and one between words.
pub(crate) fn tidy(tokens: TokenStream2) -> String {
    use proc_macro2::{Delimiter, Spacing, TokenTree};
    #[derive(Clone, Copy, PartialEq)]
    enum Prev {
        Start,
        Word,
        Close,
        Punct,
    }
    fn walk(tokens: TokenStream2, out: &mut String) {
        let mut prev = Prev::Start;
        for tt in tokens {
            match tt {
                TokenTree::Ident(_) | TokenTree::Literal(_) => {
                    if matches!(prev, Prev::Word | Prev::Close) {
                        out.push(' ');
                    }
                    out.push_str(&tt.to_string());
                    prev = Prev::Word;
                }
                TokenTree::Punct(p) => {
                    let c = p.as_char();
                    let after_value = matches!(prev, Prev::Word | Prev::Close);
                    match c {
                        ',' | ';' => {
                            out.push(c);
                            out.push(' ');
                            prev = Prev::Start;
                            continue;
                        }
                        ':' if p.spacing() == Spacing::Alone && !out.ends_with(':') => {
                            out.push_str(": ");
                            prev = Prev::Start;
                            continue;
                        }
                        '-' if out.ends_with('-') => out.push_str(" -"),
                        '+' | '*' | '/' | '%' | '=' | '|' | '^' | '-' | '&'
                            if after_value && p.spacing() == Spacing::Alone =>
                        {
                            out.push(' ');
                            out.push(c);
                            out.push(' ');
                        }
                        _ => out.push(c),
                    }
                    prev = Prev::Punct;
                }
                TokenTree::Group(g) => {
                    let (open, close) = match g.delimiter() {
                        Delimiter::Parenthesis => ("(", ")"),
                        Delimiter::Bracket => ("[", "]"),
                        Delimiter::Brace => ("{ ", " }"),
                        Delimiter::None => ("", ""),
                    };
                    if g.delimiter() == Delimiter::Brace && prev != Prev::Start {
                        out.push(' ');
                    }
                    let mut inner = String::new();
                    walk(g.stream(), &mut inner);
                    if inner.trim_end().is_empty() {
                        out.push_str(open.trim_end());
                        out.push_str(close.trim_start());
                    } else {
                        out.push_str(open);
                        out.push_str(inner.trim_end());
                        out.push_str(close);
                    }
                    prev = Prev::Close;
                }
            }
        }
    }
    let mut out = String::new();
    walk(tokens, &mut out);
    out.trim_end().to_string()
}

/// A value for a message: its compact JSON text, shortened when long.
fn shown(json: &Json) -> String {
    let text = json_text(json);
    if text.chars().count() > 80 {
        let head: String = text.chars().take(77).collect();
        format!("{head}...")
    } else {
        text
    }
}

// ---------------------------------------------------------------------------
// The Rust expression, as JSON
// ---------------------------------------------------------------------------

/// Whether the type at a place of a parameter's default is bytes (`Vec<u8>`,
/// `[u8]` or `caravan_rpc::Bytes`, references, `Option` and `Box` seen
/// through): `Vec::new()` there is the empty bytes, `""`, and
/// `vec![72, 105]` (or `&[72, 105]` for a `&[u8]`) is `"SGk="`. The SDK
/// carries each of them as bytes at every depth of a parameter, so a
/// `Vec<Vec<u8>>` or a `&[&[u8]]` is a list of bytes.
fn is_bytes(ty: &Type) -> bool {
    match ty {
        Type::Group(g) => is_bytes(&g.elem),
        Type::Paren(p) => is_bytes(&p.elem),
        Type::Reference(r) => is_bytes(&r.elem),
        Type::Slice(s) => is_u8(&s.elem),
        Type::Path(p) if p.qself.is_none() => {
            let Some(last) = p.path.segments.last() else {
                return false;
            };
            if is_bytes_path(&p.path) {
                return true;
            }
            let syn::PathArguments::AngleBracketed(args) = &last.arguments else {
                return false;
            };
            let Some(syn::GenericArgument::Type(inner)) = args.args.first() else {
                return false;
            };
            match last.ident.to_string().as_str() {
                "Option" | "Box" => is_bytes(inner),
                "Vec" => is_u8(inner),
                _ => false,
            }
        }
        _ => false,
    }
}

/// Whether `ty` is written `u8`.
fn is_u8(ty: &Type) -> bool {
    match ty {
        Type::Group(g) => is_u8(&g.elem),
        Type::Paren(p) => is_u8(&p.elem),
        Type::Path(q) => q.qself.is_none() && q.path.is_ident("u8"),
        _ => false,
    }
}

/// Whether `ty` is written as bytes the codec carries as bytes whatever an
/// author's scope names: `Vec<u8>`, `[u8]` (behind references), or
/// `caravan_rpc::Bytes` and `caravan_rpc::codec::Bytes` by their paths; not
/// under an `Option` or a `Box`, and not a bare `Bytes`, which may be an
/// author's own type.
fn written_bytes(ty: &Type) -> bool {
    match ty {
        Type::Group(g) => written_bytes(&g.elem),
        Type::Paren(p) => written_bytes(&p.elem),
        Type::Reference(r) => written_bytes(&r.elem),
        Type::Slice(s) => is_u8(&s.elem),
        Type::Path(p) if p.qself.is_none() => {
            let Some(last) = p.path.segments.last() else {
                return false;
            };
            if last.arguments.is_none() {
                return is_path(
                    &p.path,
                    &[&["caravan_rpc", "Bytes"], &["caravan_rpc", "codec", "Bytes"]],
                );
            }
            last.ident == "Vec" && generic_arg(ty, &["Vec"]).is_some_and(is_u8)
        }
        _ => false,
    }
}

/// The one type argument of `ty` when it is written `<name><T>` (`Option`,
/// `Box`, `Vec`), references and groups seen through.
fn generic_arg<'t>(ty: &'t Type, names: &[&str]) -> Option<&'t Type> {
    match ty {
        Type::Group(g) => generic_arg(&g.elem, names),
        Type::Paren(p) => generic_arg(&p.elem, names),
        Type::Reference(r) => generic_arg(&r.elem, names),
        Type::Path(p) if p.qself.is_none() => {
            let last = p.path.segments.last()?;
            if !names.contains(&last.ident.to_string().as_str()) {
                return None;
            }
            let syn::PathArguments::AngleBracketed(args) = &last.arguments else {
                return None;
            };
            match args.args.first() {
                Some(syn::GenericArgument::Type(inner)) if args.args.len() == 1 => Some(inner),
                _ => None,
            }
        }
        _ => None,
    }
}

/// The type of the value inside `Some(…)` written for a place of type `ty`:
/// `T` for an `Option<T>` (references and `Box` seen through), else `ty`.
fn some_inner(ty: &Type) -> &Type {
    match generic_arg(ty, &["Box"]) {
        Some(inner) => some_inner(inner),
        None => generic_arg(ty, &["Option"]).unwrap_or(ty),
    }
}

/// The type of an element of a list written for a place of type `ty`: `T`
/// for a `Vec<T>`, a `[T]` or a `[T; N]` (references, `Option` and `Box`
/// seen through), or `None` when the type is not a list the macro can see.
fn element(ty: &Type) -> Option<&Type> {
    match ty {
        Type::Group(g) => element(&g.elem),
        Type::Paren(p) => element(&p.elem),
        Type::Reference(r) => element(&r.elem),
        Type::Slice(s) => Some(&s.elem),
        Type::Array(a) => Some(&a.elem),
        _ => match generic_arg(ty, &["Option", "Box"]) {
            Some(inner) => element(inner),
            None => generic_arg(ty, &["Vec"]),
        },
    }
}

/// `Bytes`, `caravan_rpc::Bytes` or `caravan_rpc::codec::Bytes`.
fn is_bytes_path(path: &syn::Path) -> bool {
    path.segments.last().is_some_and(|s| s.arguments.is_none())
        && is_path(
            path,
            // A bare `Bytes` may be the author's own type of that name: what
            // is read as bytes there is claimed so ([`Claim::NamedBytes`]),
            // and the typed checks find whether it is.
            &[
                &["Bytes"],
                &["caravan_rpc", "Bytes"],
                &["caravan_rpc", "codec", "Bytes"],
            ],
        )
}

/// The JSON text a provider decodes, as the argument itself would be decoded,
/// when a call leaves `param`'s argument out; `None` when the author's tokens
/// are evaluated as written. That is the text of `#[default(json = "…")]`,
/// and, for a described wagon (`described`), the JSON value the build read
/// from any default, which is the value the file records: the forms are read
/// as written, never evaluated, so a name the author's scope gives another
/// meaning (a local `vec!`, a type or a function named `Vec`, `Some`, …)
/// cannot change the value applied. The build has checked that value
/// against the parameter's type, so the decode does not fail; it runs at
/// each call that leaves the argument out, as the JSON form's does. A wagon
/// without a description applies its `#[default = …]` tokens unchanged,
/// whatever they are: which attribute the author wrote decides, not how the
/// expression looks.
///
/// The text is given as an expression of type `&'static str`: where a list
/// form stands at a type written `Bytes`, the kind of that type chooses
/// between its two readings ([`Readings`]), as an export chooses.
pub(crate) fn applied_default(param: &ParamSpec, described: bool) -> Option<TokenStream2> {
    match param.default.as_ref()? {
        DefaultAttr::Json(lit) => {
            let text = lit.value();
            Some(quote! { #text })
        }
        DefaultAttr::Rust(expr) if described => {
            let readings = read_readings(expr, Some(&param.orig_ty)).ok()?;
            let text = |json: &Json| {
                let text = json_text(json);
                quote! { #text }
            };
            let chosen = readings.choose(text(&readings.first.0), || {
                text(&readings.as_list.as_ref().expect("a second reading").0.0)
            });
            Some(quote! { { #chosen } })
        }
        DefaultAttr::Rust(_) => None,
    }
}

/// What a default written in Rust says about the Rust type at a place of it,
/// beyond its JSON value: the typed check holds each claim against the type
/// there (`check::default_checks`), so a form is accepted only where Rust
/// would read it as a value of the type, or as one of the widenings the
/// forms above list.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Claim {
    /// A number literal with a suffix: the type is the suffix's. `bare` is
    /// the literal with no suffix (`b'H'` is `72`), the spelling advised where
    /// the suffix is the one thing the type refuses.
    Suffix {
        written: String,
        suffix: String,
        bare: String,
    },
    /// A negated integer literal: the type holds negative values. `unsigned`
    /// is the literal with no `-`, advised where that is the one thing the
    /// type refuses (`-0` for a `u8`).
    Negated { written: String, unsigned: String },
    /// A string form: the type is a string (not bytes, not an enum). `text`
    /// is the string, `json` the same as JSON.
    Text {
        written: String,
        text: String,
        json: String,
    },
    /// `HashMap::new()` or `BTreeMap::new()`: the type is a map.
    Map { written: String },
    /// A value that is not `None`, written under `depth` levels of `Some`
    /// (`5`, `Some(5)`, `Some(Some(5))`): the type has exactly that many
    /// `Option`s. `inner` is the value without its `Some`s.
    Options {
        written: String,
        inner: String,
        kind: &'static str,
        depth: usize,
    },
    /// `None`: the type is an `Option`.
    None { written: String },
    /// `b"…"` where the build cannot see whether the type is bytes (an
    /// alias, a type of the author's): its value as JSON, for the advice.
    /// The typed check refuses it, advising the JSON form where the type is
    /// bytes.
    ByteString { written: String, json: String },
    /// A list form (`vec![…]`, `Vec::new()`, an array) read as bytes because
    /// the type at its place is written `Bytes`, a name the author's own type
    /// may have: the type is bytes. `list` is the same form read as a list,
    /// as JSON, for the facts and the advice where the type is a list.
    NamedBytes { written: String, list: String },
    /// A list form at a type written `Bytes` one of whose values is no byte,
    /// in the reading where that type is bytes: `told` is what a type
    /// written as bytes is told of it, and `advised` the same with the byte
    /// that corrects it (empty where none is advised).
    NotBytes { told: String, advised: String },
}

/// A claim, and the place it is made at: the indices of the lists the
/// default steps into, outermost first.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Claimed {
    pub(crate) at: Vec<usize>,
    pub(crate) claim: Claim,
}

/// The reading of one default: the place reached, and the claims made.
#[derive(Default)]
struct Cx {
    at: Vec<usize>,
    claims: Vec<Claimed>,
    /// Whether the list about to be read is the whole default, with no
    /// `Some`, at a parameter written as bytes (`Vec<u8>`, `&[u8]`,
    /// `caravan_rpc::Bytes`): there, correcting its one wrong byte corrects
    /// the default, and that correction is advised.
    whole_bytes: bool,
    /// Whether a list form at a type written `Bytes` is read as a list (the
    /// reading for a type of that name that is not bytes), rather than as
    /// bytes.
    named_as_list: bool,
    /// The type written `Bytes` at which a list form was read as bytes, the
    /// first met: the readings differ there, and its kind decides.
    named: Option<Type>,
}

impl Cx {
    fn claim(&mut self, claim: Claim) {
        self.claims.push(Claimed {
            at: self.at.clone(),
            claim,
        });
    }
}

/// The Rust number suffixes; a literal with any other suffix is no Rust
/// number.
const SUFFIXES: [&str; 14] = [
    "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize", "f32",
    "f64",
];

/// The JSON value of a default expression written for a place of type `ty`
/// (`None` when the macro cannot see it), which says where a list form is
/// bytes on the wire: its first reading ([`Readings`]).
#[cfg(test)]
pub(crate) fn to_json(expr: &Expr, ty: Option<&Type>) -> Result<Json, Refusal> {
    place(expr, ty, &mut Cx::default())
}

/// The JSON value of a default expression, and the claims its forms make
/// about the Rust types at their places: its first reading.
#[cfg(test)]
pub(crate) fn read_claims(expr: &Expr, ty: Option<&Type>) -> Result<(Json, Vec<Claimed>), Refusal> {
    let mut cx = Cx::default();
    let json = place(expr, ty, &mut cx)?;
    Ok((json, cx.claims))
}

/// A default's JSON value and the claims its forms make.
pub(crate) type Reading = (Json, Vec<Claimed>);

/// The readings of a default. A list form at a type written `Bytes` alone
/// (`vec![72, 105]`) is bytes where that type is bytes and a list where it is
/// a list, and the build cannot see which: such a default has a reading of
/// each, and the kind of the type decides between them. An ordinary build
/// takes the reading the file states, and its checks, the ones of the
/// reading the type's kind selects, find the two the same; an export writes
/// and checks the reading the kind selects. Every other default has one
/// reading.
pub(crate) struct Readings {
    /// The reading with a type written `Bytes` taken as bytes; the only
    /// reading of any other default.
    pub(crate) first: Reading,
    /// With every list form at a type written `Bytes` read as a list, and
    /// that type: present only where the two readings differ.
    pub(crate) as_list: Option<(Reading, Type)>,
}

impl Readings {
    fn one(reading: Reading) -> Self {
        Readings {
            first: reading,
            as_list: None,
        }
    }

    /// Both readings, the first first.
    pub(crate) fn each(&self) -> impl Iterator<Item = &Reading> {
        std::iter::once(&self.first).chain(self.as_list.iter().map(|(reading, _)| reading))
    }

    /// Tokens that choose, by the kind of the type written `Bytes`, between
    /// `first` (its reading as bytes) and `as_list`, two expressions of one
    /// type; `first` alone where there is one reading.
    pub(crate) fn choose(&self, first: TokenStream2, as_list: impl FnOnce() -> TokenStream2) -> TokenStream2 {
        match &self.as_list {
            None => first,
            Some((_, named)) => {
                let as_list = as_list();
                let sdk = quote! { ::caravan_rpc::__macro_support };
                quote! {
                    if #sdk::shape::Kind::is(<#named as #sdk::shape::WireType>::KIND, #sdk::shape::Kind::Bytes) {
                        #first
                    } else {
                        #as_list
                    }
                }
            }
        }
    }
}

/// The readings of a default expression written for a place of type `ty`.
pub(crate) fn read_readings(expr: &Expr, ty: Option<&Type>) -> Result<Readings, Refusal> {
    let mut cx = Cx::default();
    let json = place(expr, ty, &mut cx)?;
    let Some(named) = cx.named else {
        return Ok(Readings::one((json, cx.claims)));
    };
    let first = (json, cx.claims);
    let mut cx = Cx {
        named_as_list: true,
        ..Cx::default()
    };
    // Read as a list, the form is read as at a type the build cannot see,
    // which takes whatever reading as bytes takes.
    let as_list = place(expr, ty, &mut cx).map(|json| (json, cx.claims));
    Ok(Readings {
        first,
        as_list: as_list.ok().map(|reading| (reading, named)),
    })
}

/// The argument of `Some(…)` when `expr` is that call, `(…)` seen through.
fn some_arg(expr: &Expr) -> Option<&Expr> {
    match strip(expr) {
        Expr::Call(call)
            if call.args.len() == 1
                && matches!(strip(&call.func), Expr::Path(f) if f.qself.is_none() && is_some_path(&f.path)) =>
        {
            Some(&call.args[0])
        }
        _ => None,
    }
}

/// A value at a place of the default (the whole of it, or an element of a
/// list): `None`, or a form under as many `Some`s as it is written with, each
/// level one `Option` of the type there, which the place claims.
fn place(expr: &Expr, ty: Option<&Type>, cx: &mut Cx) -> Result<Json, Refusal> {
    // Each place's checks name the place, a path as long as its depth, so
    // what they emit grows with the square of the depth: it stops where a
    // described wagon's types stop.
    if cx.at.len() > crate::check::MAX_DEPTH {
        return Err(Refusal::new(
            expr.span(),
            format!(
                "the default nests lists more than {} levels deep, and a described wagon binds a type at most {} levels deep",
                crate::check::MAX_DEPTH,
                crate::check::MAX_DEPTH
            ),
        ));
    }
    let (mut value, mut ty, mut depth) = (strip(expr), ty, 0);
    while let Some(arg) = some_arg(value) {
        value = strip(arg);
        ty = ty.map(some_inner);
        depth += 1;
    }
    // A type written `Bytes` alone is whole bytes too, in the reading where
    // it is bytes: a byte is corrected there as at `caravan_rpc::Bytes`.
    cx.whole_bytes = cx.at.is_empty()
        && depth == 0
        && ty.is_some_and(|ty| written_bytes(ty) || named_bytes(ty));
    let mark = cx.claims.len();
    let json = if ty.is_some_and(named_bytes) {
        read_named_bytes(value, ty, cx)
    } else {
        read(value, ty, cx)
    };
    cx.whole_bytes = false;
    let json = json?;
    // A list refused as bytes for a value that is no byte is told so, and
    // nothing else is claimed of the place in that reading.
    if cx.claims[mark..]
        .iter()
        .any(|c| c.at == cx.at && matches!(c.claim, Claim::NotBytes { .. }))
    {
        return Ok(json);
    }
    // A string form read here (`"x"`, `String::from("x")`) is a string,
    // whatever the type at the place is named.
    let text_here = cx.claims[mark..]
        .iter()
        .any(|c| c.at == cx.at && matches!(c.claim, Claim::Text { .. }));
    if json == Json::Null {
        if depth > 0 {
            return Err(Refusal::new(
                expr.span(),
                "`Some(None)` is not a default: the wire cannot tell it from `None`",
            ));
        }
        cx.claim(Claim::None {
            written: expr_text(expr),
        });
    } else {
        // The kind of the value, as `caravan_rpc`'s `shape::Kind` names it: a
        // byte string is bytes wherever it stands, and what the type there
        // takes is its own check's to say.
        let byte_string = matches!(value, Expr::Lit(ExprLit { lit: Lit::ByteStr(_), .. }));
        let kind = match &json {
            Json::Bool(_) => "Boolean",
            Json::Number(_) => "Number",
            Json::String(_) if byte_string || (!text_here && ty.is_some_and(is_bytes)) => "Bytes",
            Json::String(_) => "String",
            Json::Array(_) => "List",
            Json::Object(_) => "Map",
            Json::Null => unreachable!(),
        };
        cx.claim(Claim::Options {
            written: expr_text(expr),
            inner: expr_text(value),
            kind,
            depth,
        });
    }
    Ok(json)
}

/// A value at a place whose type is written `Bytes`: `caravan_rpc::Bytes`
/// imported, or the author's own type of that name, bytes or not. A list
/// form there is bytes or a list, whichever the type is, so it has two
/// readings ([`Readings`]). Read as bytes, a list form whose elements are
/// bytes is bytes, with a claim the typed check holds against the type
/// ([`Claim::NamedBytes`]), and the type is recorded; one whose elements are
/// not is read as a list, as at a type the build cannot see, so what it is
/// told is said of the type it meets, not of bytes. Read as a list
/// (`named_as_list`), every list form is a list.
fn read_named_bytes(value: &Expr, ty: Option<&Type>, cx: &mut Cx) -> Result<Json, Refusal> {
    let list_form = matches!(value, Expr::Array(_) | Expr::Macro(_) | Expr::Reference(_) | Expr::Call(_));
    if !list_form {
        return read(value, ty, cx);
    }
    if cx.named_as_list {
        return read(value, None, cx);
    }
    let (mark, whole) = (cx.claims.len(), cx.whole_bytes);
    let as_list = read(value, None, cx);
    let list_claims: Vec<Claimed> = cx.claims.drain(mark..).collect();
    cx.whole_bytes = whole;
    match read(value, ty, cx) {
        Ok(Json::String(s))
            if !cx.claims[mark..]
                .iter()
                .any(|c| c.at == cx.at && matches!(c.claim, Claim::Text { .. })) =>
        {
            let list = as_list.as_ref().map(json_text).unwrap_or_default();
            if cx.named.is_none() {
                cx.named = ty.map(|ty| unreferenced(ty).clone());
            }
            cx.claim(Claim::NamedBytes {
                written: expr_text(value),
                list,
            });
            Ok(Json::String(s))
        }
        Ok(other) => Ok(other),
        // A value that is no byte: where the type is bytes, the list is
        // refused for it, told as at a type written as bytes; where it is a
        // list, the other reading takes the list.
        Err(refusal) => match as_list {
            Ok(list) => {
                drop(list_claims);
                // What is told without the byte that corrects it, for where
                // that byte is not advised.
                let mut plain = Cx {
                    at: cx.at.clone(),
                    ..Cx::default()
                };
                let told = match read(value, ty, &mut plain) {
                    Err(plain) => plain.message,
                    Ok(_) => refusal.message.clone(),
                };
                let advised = if told == refusal.message {
                    String::new()
                } else {
                    refusal.message
                };
                cx.claims.truncate(mark);
                if cx.named.is_none() {
                    cx.named = ty.map(|ty| unreferenced(ty).clone());
                }
                cx.claim(Claim::NotBytes { told, advised });
                Ok(list)
            }
            Err(_) => Err(refusal),
        },
    }
}

/// `ty` with its references, groups and parentheses removed.
fn unreferenced(ty: &Type) -> &Type {
    match ty {
        Type::Group(g) => unreferenced(&g.elem),
        Type::Paren(p) => unreferenced(&p.elem),
        Type::Reference(r) => unreferenced(&r.elem),
        _ => ty,
    }
}

/// Whether `ty` is written `Bytes` alone (behind references): the name of
/// `caravan_rpc::Bytes` imported, or of an author's own type.
fn named_bytes(ty: &Type) -> bool {
    match ty {
        Type::Group(g) => named_bytes(&g.elem),
        Type::Paren(p) => named_bytes(&p.elem),
        Type::Reference(r) => named_bytes(&r.elem),
        Type::Path(p) => p.qself.is_none() && p.path.leading_colon.is_none() && p.path.is_ident("Bytes"),
        _ => false,
    }
}

fn read(expr: &Expr, ty: Option<&Type>, cx: &mut Cx) -> Result<Json, Refusal> {
    let bytes = ty.is_some_and(is_bytes);
    match expr {
        Expr::Group(g) => read(&g.expr, ty, cx),
        Expr::Paren(p) => read(&p.expr, ty, cx),
        // A byte string is bytes where the type is (`b"Hi"` for a
        // `Vec<u8>`).
        Expr::Lit(ExprLit {
            lit: Lit::ByteStr(b),
            ..
        }) => byte_string(b, bytes, ty, cx),
        Expr::Lit(ExprLit { lit, .. }) => literal(lit, false, cx),
        Expr::Unary(u) if matches!(u.op, UnOp::Neg(_)) => match strip(&u.expr) {
            Expr::Lit(ExprLit {
                lit: lit @ (Lit::Int(_) | Lit::Float(_)),
                ..
            }) => literal(lit, true, cx),
            _ => Err(Refusal::new(
                expr.span(),
                format!(
                    "`{}`: only a number literal can be negated (`-3`, `-0.5`)",
                    expr_text(expr)
                ),
            )),
        },
        Expr::Path(p) if p.qself.is_none() && is_none_path(&p.path) => Ok(Json::Null),
        Expr::Call(call) => call_form(expr, call, ty, cx),
        Expr::MethodCall(m) => {
            let method = m.method.to_string();
            if m.args.is_empty()
                && m.turbofish.is_none()
                && matches!(method.as_str(), "to_string" | "to_owned" | "into")
                && let Some(text) = string_literal(&m.receiver)?
            {
                return Ok(text_form(expr, text, cx));
            }
            Err(unsupported(expr))
        }
        Expr::Macro(m) if is_path(&m.mac.path, &[&["vec"], &["std", "vec"], &["alloc", "vec"]]) => {
            let elems = Punctuated::<Expr, Token![,]>::parse_terminated
                .parse2(m.mac.tokens.clone())
                .map_err(|_| {
                    Refusal::new(
                        expr.span(),
                        "`vec!` is accepted as a list of the forms below, `vec![a, b]`; `vec![x; n]` is not",
                    )
                })?;
            elements(elems.iter(), bytes, ty.and_then(element), cx)
        }
        Expr::Array(a) => elements(a.elems.iter(), bytes, ty.and_then(element), cx),
        Expr::Reference(r)
            if r.mutability.is_none() && matches!(strip(&r.expr), Expr::Array(_)) =>
        {
            read(&r.expr, ty, cx)
        }
        _ => Err(unsupported(expr)),
    }
}

/// The string `text`, written as the string form `expr`, which claims a
/// string place.
fn text_form(expr: &Expr, text: String, cx: &mut Cx) -> Json {
    let json = Json::String(text.clone());
    cx.claim(Claim::Text {
        written: expr_text(expr),
        text,
        json: json_text(&json),
    });
    json
}

fn strip(expr: &Expr) -> &Expr {
    match expr {
        Expr::Group(g) => strip(&g.expr),
        Expr::Paren(p) => strip(&p.expr),
        other => other,
    }
}

fn unsupported(expr: &Expr) -> Refusal {
    Refusal::new(
        expr.span(),
        format!(
            "`{}` is not a form this check can read; the forms read are {FORMS}",
            expr_text(expr)
        ),
    )
}

/// The text of a string literal, `(…)` and groups seen through; a string
/// literal with a suffix is refused.
fn string_literal(expr: &Expr) -> Result<Option<String>, Refusal> {
    match strip(expr) {
        Expr::Lit(ExprLit {
            lit: Lit::Str(s), ..
        }) => {
            if !s.suffix().is_empty() {
                return Err(suffixed_string(s));
            }
            Ok(Some(s.value()))
        }
        _ => Ok(None),
    }
}

fn suffixed_string(s: &LitStr) -> Refusal {
    Refusal::new(
        s.span(),
        format!(
            "the string literal {:?} has the suffix `{}`, and a string literal takes none",
            s.value(),
            s.suffix()
        ),
    )
}

/// Whether `path` is one of `options`, each a list of segments, written with a
/// leading `::` or not.
fn is_path(path: &syn::Path, options: &[&[&str]]) -> bool {
    let names: Vec<String> = path.segments.iter().map(|s| s.ident.to_string()).collect();
    options
        .iter()
        .any(|o| names.len() == o.len() && names.iter().zip(*o).all(|(a, b)| a == b))
}

fn is_some_path(path: &syn::Path) -> bool {
    is_path(
        path,
        &[
            &["Some"],
            &["Option", "Some"],
            &["std", "option", "Option", "Some"],
            &["core", "option", "Option", "Some"],
        ],
    )
}

fn is_none_path(path: &syn::Path) -> bool {
    is_path(
        path,
        &[
            &["None"],
            &["Option", "None"],
            &["std", "option", "Option", "None"],
            &["core", "option", "Option", "None"],
        ],
    )
}

/// A call: `Some(x)`, `String::from("x")`, `String::new()`, `Vec::new()`.
fn call_form(
    whole: &Expr,
    call: &syn::ExprCall,
    ty: Option<&Type>,
    cx: &mut Cx,
) -> Result<Json, Refusal> {
    let bytes = ty.is_some_and(is_bytes);
    let Expr::Path(func) = strip(&call.func) else {
        return Err(unsupported(whole));
    };
    if func.qself.is_some() {
        return Err(unsupported(whole));
    }
    let path = &func.path;
    let args: Vec<&Expr> = call.args.iter().collect();
    if is_some_path(path) && args.len() == 1 {
        // A place's `Some`s are read by `place`.
        return place(whole, ty, cx);
    }
    if is_path(
        path,
        &[
            &["String", "from"],
            &["std", "string", "String", "from"],
            &["alloc", "string", "String", "from"],
        ],
    ) && args.len() == 1
        && let Some(text) = string_literal(args[0])?
    {
        return Ok(text_form(whole, text, cx));
    }
    if is_path(
        path,
        &[
            &["String", "new"],
            &["std", "string", "String", "new"],
            &["alloc", "string", "String", "new"],
        ],
    ) && args.is_empty()
    {
        return Ok(text_form(whole, String::new(), cx));
    }
    if is_path(
        path,
        &[
            &["HashMap", "new"],
            &["BTreeMap", "new"],
            &["std", "collections", "HashMap", "new"],
            &["std", "collections", "BTreeMap", "new"],
            &["alloc", "collections", "BTreeMap", "new"],
        ],
    ) && args.is_empty()
    {
        cx.claim(Claim::Map {
            written: expr_text(whole),
        });
        return Ok(Json::Object(Vec::new()));
    }
    if is_vec_new(path) && args.is_empty() {
        return Ok(if bytes {
            Json::String(String::new())
        } else {
            Json::Array(Vec::new())
        });
    }
    Err(unsupported(whole))
}

/// `Vec::new`, `Vec::<T>::new`, `std::vec::Vec::new`.
fn is_vec_new(path: &syn::Path) -> bool {
    let names: Vec<String> = path.segments.iter().map(|s| s.ident.to_string()).collect();
    matches!(
        names
            .iter()
            .map(String::as_str)
            .collect::<Vec<_>>()
            .as_slice(),
        ["Vec", "new"] | ["std", "vec", "Vec", "new"] | ["alloc", "vec", "Vec", "new"]
    )
}

/// The elements of a list, each written for a place of type `elem`. For a
/// bytes place they are byte literals and the value is their padded base64.
fn elements<'a>(
    elems: impl Iterator<Item = &'a Expr>,
    bytes: bool,
    elem: Option<&Type>,
    cx: &mut Cx,
) -> Result<Json, Refusal> {
    // Whether this list is the whole default at a parameter written as bytes.
    let whole = std::mem::take(&mut cx.whole_bytes);
    if !bytes {
        let mut out = Vec::new();
        for (i, e) in elems.enumerate() {
            cx.at.push(i);
            let value = place(e, elem, cx);
            cx.at.pop();
            out.push(value?);
        }
        return Ok(Json::Array(out));
    }
    // A byte is a `u8`, seen in the signature: what an element claims of its
    // type is decided here. Every byte is read, so that the one correction
    // advised is the whole of it: a wrong byte's correction is advised only
    // where it is the one wrong byte of a list that is the whole default.
    let mut octets = Vec::new();
    // Each wrong byte: where it is, what is wrong, and the byte that corrects
    // it, where one does (none for `300`, `-1`, `None`).
    let mut wrong: Vec<(Span, String, Option<u8>)> = Vec::new();
    for (i, e) in elems.enumerate() {
        let mut own = Cx::default();
        let value = match place(e, None, &mut own) {
            Ok(value) => value,
            Err(refused) if wrong.is_empty() => return Err(refused),
            Err(refused) => {
                wrong.push((refused.span, refused.message, None));
                break;
            }
        };
        let at: String = cx.at.iter().chain([&i]).map(|i| format!("[{i}]")).collect();
        let written = expr_text(e);
        let (mut suffix, mut negated, mut none, mut under_some) = (None, false, false, false);
        for claimed in own.claims {
            match claimed.claim {
                Claim::Options { depth, .. } if depth > 0 => under_some = true,
                Claim::Suffix { suffix: s, .. } if s != "u8" => suffix = Some(s),
                Claim::Negated { .. } => negated = true,
                Claim::None { .. } => none = true,
                _ => {}
            }
        }
        let octet = match &value {
            Json::Number(n) if n.token == Token::Integer => n.text.parse::<u8>().ok(),
            _ => None,
        };
        // The fault no one edit corrects is told first: the value.
        let told = if none {
            format!("the byte at `{at}` is `None`, and a byte is a `u8`, which is no `Option`")
        } else if octet.is_none() {
            let is = match &value {
                Json::Number(n) => format!("{n}"),
                other => shown(other),
            };
            format!(
                "the byte at `{at}` is {is}, written `{written}`, and a byte is a `u8`, an integer from 0 to 255"
            )
        } else if let Some(suffix) = &suffix {
            format!(
                "the byte at `{at}` is written `{written}`, {} literal, and a byte is a `u8`",
                article(suffix)
            )
        } else if negated {
            format!(
                "the byte at `{at}` is written `{written}`, a negated integer, and a byte is a `u8`, which is unsigned"
            )
        } else if under_some {
            format!(
                "the byte at `{at}` is written `{written}`, under `Some`, and a byte is a `u8`, which is no `Option`"
            )
        } else {
            octets.extend(octet);
            continue;
        };
        let corrected = if none { None } else { octet };
        wrong.push((e.span(), told, corrected));
    }
    if let Some((span, told, corrected)) = wrong.first() {
        let message = match corrected {
            Some(byte) if whole && wrong.len() == 1 => format!("{told}; write `{byte}`"),
            _ => told.clone(),
        };
        return Err(Refusal::new(*span, message));
    }
    Ok(Json::String(base64(&octets)))
}

/// A byte string, `b"…"`: bytes, where the type at its place is written as
/// bytes. Where the type is written and is no bytes, it is refused as such;
/// where the build cannot see the type (an alias, a type of the author's),
/// its bytes are read and the typed check decides ([`Claim::ByteString`]).
fn byte_string(b: &syn::LitByteStr, bytes: bool, ty: Option<&Type>, cx: &mut Cx) -> Result<Json, Refusal> {
    if !b.suffix().is_empty() {
        return Err(Refusal::new(
            b.span(),
            format!(
                "the byte string `{}` has the suffix `{}`, and a byte string takes none",
                quote! { #b }.to_string(),
                b.suffix()
            ),
        ));
    }
    if bytes {
        return Ok(Json::String(base64(&b.value())));
    }
    if ty.is_some_and(visibly_not_bytes) {
        return Err(Refusal::new(
            b.span(),
            "a byte string is a default for bytes (`Vec<u8>`, `&[u8]`, `caravan_rpc::Bytes`), and the type here is not bytes",
        ));
    }
    let json = Json::String(base64(&b.value()));
    cx.claim(Claim::ByteString {
        written: quote! { #b }.to_string(),
        json: json_text(&json),
    });
    Ok(json)
}

/// Whether `ty` is written as a type the build knows, and it is no bytes: a
/// primitive, `str`, `String`, a `Vec`, a slice or an array of something
/// other than `u8`, a map, or an `Option`, a `Box` or a reference of one.
fn visibly_not_bytes(ty: &Type) -> bool {
    match ty {
        Type::Group(g) => visibly_not_bytes(&g.elem),
        Type::Paren(p) => visibly_not_bytes(&p.elem),
        Type::Reference(r) => visibly_not_bytes(&r.elem),
        Type::Slice(s) => !is_u8(&s.elem),
        Type::Array(a) => !is_u8(&a.elem),
        Type::Tuple(_) => true,
        Type::Path(p) if p.qself.is_none() => {
            let Some(last) = p.path.segments.last() else {
                return false;
            };
            let name = last.ident.to_string();
            match name.as_str() {
                "Option" | "Box" => generic_arg(ty, &["Option", "Box"]).is_some_and(visibly_not_bytes),
                "Vec" => generic_arg(ty, &["Vec"]).is_some_and(|t| !is_u8(t)),
                "String" | "str" | "bool" | "char" | "f32" | "f64" | "HashMap" | "BTreeMap" => true,
                n => SUFFIXES.contains(&n),
            }
        }
        _ => false,
    }
}

/// "a `u8`" or "an `i64`": a Rust number type's name with its article.
pub(crate) fn article(name: &str) -> String {
    let an = name.starts_with('i');
    format!("{} `{name}`", if an { "an" } else { "a" })
}

/// The digits of a decimal integer, without leading zeros.
fn trimmed(digits: &str) -> &str {
    let t = digits.trim_start_matches('0');
    if t.is_empty() { "0" } else { t }
}

fn literal(lit: &Lit, negative: bool, cx: &mut Cx) -> Result<Json, Refusal> {
    // A literal token may carry its sign, as an attribute may pass it
    // (`#[default = -0]`): the same literal, negated.
    let digits_of = |lit: &Lit| match lit {
        Lit::Int(i) => Some(i.base10_digits().to_string()),
        Lit::Float(f) => Some(f.base10_digits().to_string()),
        _ => None,
    };
    if let Some(digits) = digits_of(lit)
        && let Some(unsigned) = digits.strip_prefix('-')
    {
        let unsigned = match lit {
            Lit::Int(i) => Lit::Int(syn::LitInt::new(&format!("{unsigned}{}", i.suffix()), lit.span())),
            Lit::Float(f) => Lit::Float(syn::LitFloat::new(&format!("{unsigned}{}", f.suffix()), lit.span())),
            _ => unreachable!(),
        };
        return literal(&unsigned, !negative, cx);
    }
    let tokens = quote! { #lit }.to_string();
    let written = if negative {
        format!("-{tokens}")
    } else {
        tokens.clone()
    };
    let suffix = match lit {
        Lit::Int(i) => i.suffix(),
        Lit::Float(f) => f.suffix(),
        _ => "",
    };
    if !suffix.is_empty() && !SUFFIXES.contains(&suffix) {
        return Err(Refusal::new(
            lit.span(),
            format!("`{written}` has the suffix `{suffix}`, which is no Rust number type"),
        ));
    }
    let float_suffix = matches!(suffix, "f32" | "f64");
    let number = match lit {
        Lit::Bool(b) if !negative => return Ok(Json::Bool(b.value)),
        Lit::Str(s) if !negative => {
            if !s.suffix().is_empty() {
                return Err(suffixed_string(s));
            }
            let json = Json::String(s.value());
            cx.claim(Claim::Text {
                written,
                text: s.value(),
                json: json_text(&json),
            });
            return Ok(json);
        }
        // `b'H'` is the `u8` 72.
        Lit::Byte(b) if !negative && b.suffix().is_empty() => {
            cx.claim(Claim::Suffix {
                written,
                suffix: "u8".into(),
                bare: b.value().to_string(),
            });
            return Ok(Json::Number(Number {
                text: b.value().to_string(),
                token: Token::Integer,
            }));
        }
        Lit::Int(i) if !float_suffix => {
            // Any number of digits: the type that receives it says whether
            // it holds the value (`check::default_checks`).
            let digits = trimmed(i.base10_digits());
            let text = if negative && digits != "0" {
                format!("-{digits}")
            } else {
                digits.to_string()
            };
            if !text.parse::<f64>().is_ok_and(f64::is_finite) {
                return Err(Refusal::new(
                    lit.span(),
                    format!("the integer {text} is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it"),
                ));
            }
            if negative {
                cx.claim(Claim::Negated {
                    written: written.clone(),
                    unsigned: tokens.clone(),
                });
            }
            Number {
                text,
                token: Token::Integer,
            }
        }
        Lit::Int(_) | Lit::Float(_) => {
            if matches!(lit, Lit::Float(_)) && !suffix.is_empty() && !float_suffix {
                return Err(Refusal::new(
                    lit.span(),
                    format!("`{written}` is a float literal with an integer suffix, which is no Rust number"),
                ));
            }
            let digits = match lit {
                Lit::Int(i) => i.base10_digits(),
                Lit::Float(f) => f.base10_digits(),
                _ => unreachable!(),
            };
            let parsed: f64 = digits.parse().unwrap_or(f64::NAN);
            // The sign may be a `-` before the literal or, in a literal token
            // that carries it (`#[default = -0.0]` in an attribute), in the
            // digits.
            let value = if negative { -parsed } else { parsed };
            if !value.is_finite() {
                return Err(Refusal::new(
                    lit.span(),
                    format!("`{written}` is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it"),
                ));
            }
            // A Rust float literal is no integer token, whatever its value
            // (`Token::Fraction`): its text is spelled with a fraction so the
            // value reads as written, `-0.0` included.
            let text = if value == 0.0 && value.is_sign_negative() {
                String::from("-0.0")
            } else {
                let spelled = es_number(value);
                if spelled.contains(['.', 'e', 'E']) {
                    spelled
                } else {
                    format!("{spelled}.0")
                }
            };
            Number {
                text,
                token: Token::Fraction,
            }
        }
        _ => {
            return Err(Refusal::new(
                lit.span(),
                format!("this literal is not a default form; the forms read are {FORMS}"),
            ));
        }
    };
    if !suffix.is_empty() {
        let bare = written.strip_suffix(suffix).unwrap_or(&written).to_string();
        cx.claim(Claim::Suffix {
            written,
            suffix: suffix.to_string(),
            bare,
        });
    }
    Ok(Json::Number(number))
}

// ---------------------------------------------------------------------------
// `#[default(json = "…")]`
// ---------------------------------------------------------------------------

/// The JSON text of `#[default(json = "<JSON>")]`, which the attribute parser
/// records as the parameter's default ([`DefaultAttr::Json`]). Refuses text
/// that is not JSON the wire carries. The handler decodes the value as the
/// parameter's type each time a call leaves the argument out; on a described
/// wagon the build has already checked that the value is the file's default.
pub(crate) fn json_attr(list: &syn::MetaList) -> syn::Result<LitStr> {
    let mut lit: Option<LitStr> = None;
    list.parse_nested_meta(|meta| {
        if meta.path.is_ident("json") && lit.is_none() {
            lit = Some(meta.value()?.parse::<LitStr>().map_err(|e| {
                syn::Error::new(
                    e.span(),
                    "#[default(json = ...)] takes a string literal holding JSON",
                )
            })?);
            Ok(())
        } else {
            Err(meta.error("expected #[default = <expr>] or #[default(json = \"<JSON>\")]"))
        }
    })?;
    let Some(lit) = lit else {
        return Err(syn::Error::new_spanned(
            list,
            "expected #[default = <expr>] or #[default(json = \"<JSON>\")]",
        ));
    };
    if !lit.suffix().is_empty() {
        let refused = suffixed_string(&lit);
        return Err(syn::Error::new(refused.span, refused.message));
    }
    if let Err(e) = parse_json(&lit.value()) {
        return Err(syn::Error::new(
            lit.span(),
            format!("#[default(json = ...)] is not valid JSON for the wire: {e}"),
        ));
    }
    Ok(lit)
}

// ---------------------------------------------------------------------------
// A JSON value, as Rust
// ---------------------------------------------------------------------------

/// How a generator writes a description's default in Rust.
#[derive(Debug)]
pub(crate) enum DefaultForm {
    /// An expression for `#[default = <expr>]`, owned values: a `String` is
    /// `String::from("x")`. A borrowed parameter (`&str`) writes the bare
    /// literal instead.
    Expr(TokenStream2),
    /// The value is none of the expression forms: write
    /// `#[default(json = "<this text>")]`.
    Json(String),
}

/// The Rust form of `json`, the default of a parameter of type `ty`. The form
/// read back by [`to_json`] is `json` again.
pub(crate) fn rust_form(json: &Json, ty: &model::Type) -> DefaultForm {
    let fallback = || DefaultForm::Json(json_text(json));
    if *json == Json::Null {
        return if ty.nullable {
            DefaultForm::Expr(quote! { ::std::option::Option::None })
        } else {
            fallback()
        };
    }
    let form = match (&ty.kind, json) {
        (Kind::Boolean, Json::Bool(b)) => quote! { #b },
        (Kind::Integer, Json::Number(n)) => match n.text.parse::<i64>() {
            Ok(v) if n.token == Token::Integer && v.unsigned_abs() <= MAX_SAFE as u64 => {
                number_tokens(&v.to_string())
            }
            _ => return fallback(),
        },
        (Kind::Number, Json::Number(n)) => match n.text.parse::<f64>() {
            // `{:?}` gives `1.0`, `0.5`, `1e21`, `1.5e-7`: each a Rust float literal.
            Ok(v) if v.is_finite() => number_tokens(&format!("{v:?}")),
            _ => return fallback(),
        },
        (Kind::String, Json::String(s)) => quote! { ::std::string::String::from(#s) },
        (Kind::List(element), Json::Array(items)) => {
            if items.is_empty() {
                quote! { ::std::vec::Vec::new() }
            } else {
                let mut parts = Vec::new();
                for item in items {
                    match rust_form(item, element) {
                        DefaultForm::Expr(e) => parts.push(e),
                        DefaultForm::Json(_) => return fallback(),
                    }
                }
                quote! { ::std::vec![#(#parts),*] }
            }
        }
        _ => return fallback(),
    };
    if ty.nullable {
        DefaultForm::Expr(quote! { ::std::option::Option::Some(#form) })
    } else {
        DefaultForm::Expr(form)
    }
}

/// A number's tokens: a `-` and the literal, since a negative literal token is
/// not one every parser takes.
fn number_tokens(text: &str) -> TokenStream2 {
    let (negative, digits) = match text.strip_prefix('-') {
        Some(rest) => (true, rest),
        None => (false, text),
    };
    let lit: TokenStream2 = digits.parse().unwrap_or_default();
    if negative {
        quote! { -#lit }
    } else {
        lit
    }
}

// ---------------------------------------------------------------------------
// JSON text: writing and reading
// ---------------------------------------------------------------------------

/// A value as compact JSON text. Strings are escaped as ECMAScript's
/// `JSON.stringify` escapes them; members keep the order given.
pub(crate) fn json_text(json: &Json) -> String {
    let mut out = String::new();
    write_json(json, &mut out);
    out
}

fn write_json(json: &Json, out: &mut String) {
    match json {
        Json::Null => out.push_str("null"),
        Json::Bool(b) => out.push_str(if *b { "true" } else { "false" }),
        Json::Number(n) => out.push_str(&n.text),
        Json::String(s) => write_string(s, out),
        Json::Array(items) => {
            out.push('[');
            for (i, item) in items.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                write_json(item, out);
            }
            out.push(']');
        }
        Json::Object(members) => {
            out.push('{');
            for (i, (k, v)) in members.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                write_string(k, out);
                out.push(':');
                write_json(v, out);
            }
            out.push('}');
        }
    }
}

fn write_string(s: &str, out: &mut String) {
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{8}' => out.push_str("\\b"),
            '\t' => out.push_str("\\t"),
            '\n' => out.push_str("\\n"),
            '\u{c}' => out.push_str("\\f"),
            '\r' => out.push_str("\\r"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
}

/// ECMAScript's Number-to-String of `v`, which `wire/interface.md` §10 adopts
/// for a number in a description: `1`, `0.1`, `1e+21`, `1.5e-7`,
/// `1000000000000000.2`. Zero, either sign, is `0`. The reader's own spelling,
/// so a default is spelled here exactly as a reader expects it.
pub(crate) fn es_number(v: f64) -> String {
    crate::description::text::number(v)
}

/// Parse the text of `#[default(json = "…")]`: one JSON value the wire can
/// carry. Each number is kept as written, whatever its spelling, for the
/// checks that know the type receiving it; a number that is not finite, a
/// spelling of negative zero other than `-0` (no type takes one: it is not an
/// integer token, and no float may default to negative zero) and an object
/// with a repeated key are refused; nesting stops at 100 levels.
pub(crate) fn parse_json(text: &str) -> Result<Json, String> {
    let mut p = Reader {
        bytes: text.as_bytes(),
        text,
        at: 0,
    };
    p.skip_ws();
    let value = p.value(0)?;
    p.skip_ws();
    if p.at != p.bytes.len() {
        return Err(p.error("text after the JSON value"));
    }
    Ok(value)
}

struct Reader<'a> {
    bytes: &'a [u8],
    text: &'a str,
    at: usize,
}

impl Reader<'_> {
    fn error(&self, what: &str) -> String {
        format!("{what} at byte {}", self.at)
    }

    fn skip_ws(&mut self) {
        while matches!(self.bytes.get(self.at), Some(b' ' | b'\t' | b'\n' | b'\r')) {
            self.at += 1;
        }
    }

    fn eat(&mut self, byte: u8) -> bool {
        if self.bytes.get(self.at) == Some(&byte) {
            self.at += 1;
            true
        } else {
            false
        }
    }

    fn value(&mut self, depth: usize) -> Result<Json, String> {
        match self.bytes.get(self.at) {
            None => Err(self.error("the text ends before a value")),
            Some(b'n') => self.word("null", Json::Null),
            Some(b't') => self.word("true", Json::Bool(true)),
            Some(b'f') => self.word("false", Json::Bool(false)),
            Some(b'"') => Ok(Json::String(self.string()?)),
            Some(b'[') => {
                if depth >= MAX_JSON_DEPTH {
                    return Err(self.error("nesting deeper than 100 levels"));
                }
                self.at += 1;
                let mut items = Vec::new();
                self.skip_ws();
                if self.eat(b']') {
                    return Ok(Json::Array(items));
                }
                loop {
                    self.skip_ws();
                    items.push(self.value(depth + 1)?);
                    self.skip_ws();
                    if self.eat(b',') {
                        continue;
                    }
                    if self.eat(b']') {
                        return Ok(Json::Array(items));
                    }
                    return Err(self.error("expected `,` or `]`"));
                }
            }
            Some(b'{') => {
                if depth >= MAX_JSON_DEPTH {
                    return Err(self.error("nesting deeper than 100 levels"));
                }
                self.at += 1;
                let mut members: Vec<(String, Json)> = Vec::new();
                self.skip_ws();
                if self.eat(b'}') {
                    return Ok(Json::Object(members));
                }
                loop {
                    self.skip_ws();
                    if self.bytes.get(self.at) != Some(&b'"') {
                        return Err(self.error("expected a member name"));
                    }
                    let key = self.string()?;
                    if members.iter().any(|(k, _)| *k == key) {
                        return Err(self.error(&format!("the member {key:?} is repeated")));
                    }
                    self.skip_ws();
                    if !self.eat(b':') {
                        return Err(self.error("expected `:`"));
                    }
                    self.skip_ws();
                    members.push((key, self.value(depth + 1)?));
                    self.skip_ws();
                    if self.eat(b',') {
                        continue;
                    }
                    if self.eat(b'}') {
                        return Ok(Json::Object(members));
                    }
                    return Err(self.error("expected `,` or `}`"));
                }
            }
            Some(b'-' | b'0'..=b'9') => self.number(),
            Some(_) => Err(self.error("expected a JSON value")),
        }
    }

    fn word(&mut self, word: &str, value: Json) -> Result<Json, String> {
        if self.text[self.at..].starts_with(word) {
            self.at += word.len();
            Ok(value)
        } else {
            Err(self.error("expected a JSON value"))
        }
    }

    fn number(&mut self) -> Result<Json, String> {
        let start = self.at;
        self.eat(b'-');
        match self.bytes.get(self.at) {
            Some(b'0') => self.at += 1,
            Some(b'1'..=b'9') => {
                while matches!(self.bytes.get(self.at), Some(b'0'..=b'9')) {
                    self.at += 1;
                }
            }
            _ => return Err(self.error("expected a digit")),
        }
        let mut plain = true;
        if self.eat(b'.') {
            plain = false;
            if !matches!(self.bytes.get(self.at), Some(b'0'..=b'9')) {
                return Err(self.error("expected a digit after `.`"));
            }
            while matches!(self.bytes.get(self.at), Some(b'0'..=b'9')) {
                self.at += 1;
            }
        }
        if matches!(self.bytes.get(self.at), Some(b'e' | b'E')) {
            plain = false;
            self.at += 1;
            if matches!(self.bytes.get(self.at), Some(b'+' | b'-')) {
                self.at += 1;
            }
            if !matches!(self.bytes.get(self.at), Some(b'0'..=b'9')) {
                return Err(self.error("expected a digit in the exponent"));
            }
            while matches!(self.bytes.get(self.at), Some(b'0'..=b'9')) {
                self.at += 1;
            }
        }
        let spelled = &self.text[start..self.at];
        let value: f64 = spelled.parse().map_err(|_| self.error("not a number"))?;
        if !value.is_finite() {
            return Err(self.error(&format!(
                "the number {spelled} is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it"
            )));
        }
        // Whether the token is an integer, and in the range of the wire's
        // integers, depends on the type that receives it: a `number` may be
        // any finite double, spelled any way JSON spells one (`1.50`, `1e2`,
        // `1000000000000000000`), and negative zero is no default of a
        // float, which a description cannot state, while `-0` is the integer
        // 0. The checks that know the type decide (`check::default_checks`);
        // the token is kept as written for them, with its kind.
        let number = Number::json(spelled);
        debug_assert_eq!(number.token == Token::Integer, plain);
        Ok(Json::Number(number))
    }

    fn string(&mut self) -> Result<String, String> {
        self.at += 1;
        let mut out = String::new();
        loop {
            let Some(rest) = self.text.get(self.at..) else {
                return Err(self.error("the text ends inside a string"));
            };
            let Some(c) = rest.chars().next() else {
                return Err(self.error("the text ends inside a string"));
            };
            match c {
                '"' => {
                    self.at += 1;
                    return Ok(out);
                }
                '\\' => {
                    self.at += 1;
                    let Some(&e) = self.bytes.get(self.at) else {
                        return Err(self.error("the text ends inside a string"));
                    };
                    self.at += 1;
                    match e {
                        b'"' => out.push('"'),
                        b'\\' => out.push('\\'),
                        b'/' => out.push('/'),
                        b'b' => out.push('\u{8}'),
                        b'f' => out.push('\u{c}'),
                        b'n' => out.push('\n'),
                        b'r' => out.push('\r'),
                        b't' => out.push('\t'),
                        b'u' => {
                            let first = self.hex4()?;
                            let code = if (0xD800..0xDC00).contains(&first) {
                                if self.text[self.at..].starts_with("\\u") {
                                    self.at += 2;
                                    let second = self.hex4()?;
                                    if !(0xDC00..0xE000).contains(&second) {
                                        return Err(self.error("a lone surrogate"));
                                    }
                                    0x10000 + ((first - 0xD800) << 10) + (second - 0xDC00)
                                } else {
                                    return Err(self.error("a lone surrogate"));
                                }
                            } else if (0xDC00..0xE000).contains(&first) {
                                return Err(self.error("a lone surrogate"));
                            } else {
                                first
                            };
                            match char::from_u32(code) {
                                Some(c) => out.push(c),
                                None => return Err(self.error("not a character")),
                            }
                        }
                        _ => return Err(self.error("an unknown escape")),
                    }
                }
                c if (c as u32) < 0x20 => {
                    return Err(self.error("a control character in a string, which JSON escapes"));
                }
                c => {
                    out.push(c);
                    self.at += c.len_utf8();
                }
            }
        }
    }

    fn hex4(&mut self) -> Result<u32, String> {
        let Some(digits) = self.text.get(self.at..self.at + 4) else {
            return Err(self.error("expected four hexadecimal digits"));
        };
        if !digits.bytes().all(|b| b.is_ascii_hexdigit()) {
            return Err(self.error("expected four hexadecimal digits"));
        }
        self.at += 4;
        u32::from_str_radix(digits, 16).map_err(|_| self.error("expected four hexadecimal digits"))
    }
}

// ---------------------------------------------------------------------------
// Base64
// ---------------------------------------------------------------------------

/// Padded standard base64 (RFC 4648 §4), as the wire carries bytes.
fn base64(input: &[u8]) -> String {
    const ALPHABET: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    for chunk in input.chunks(3) {
        let b = [
            chunk[0],
            *chunk.get(1).unwrap_or(&0),
            *chunk.get(2).unwrap_or(&0),
        ];
        let n = (u32::from(b[0]) << 16) | (u32::from(b[1]) << 8) | u32::from(b[2]);
        out.push(ALPHABET[(n >> 18) as usize & 63] as char);
        out.push(ALPHABET[(n >> 12) as usize & 63] as char);
        out.push(if chunk.len() > 1 {
            ALPHABET[(n >> 6) as usize & 63] as char
        } else {
            '='
        });
        out.push(if chunk.len() > 2 {
            ALPHABET[n as usize & 63] as char
        } else {
            '='
        });
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn expr(text: &str) -> Expr {
        syn::parse_str(text).unwrap_or_else(|e| panic!("{text}: {e}"))
    }

    fn json_of(text: &str) -> Json {
        match to_json(&expr(text), None) {
            Ok(v) => v,
            Err(r) => panic!("{text}: {}", r.message),
        }
    }

    fn num(text: &str) -> Json {
        Json::Number(Number::json(text))
    }

    fn text(s: &str) -> Json {
        Json::String(s.to_string())
    }

    #[test]
    fn literals() {
        assert_eq!(json_of("true"), Json::Bool(true));
        assert_eq!(json_of("false"), Json::Bool(false));
        assert_eq!(json_of("3"), num("3"));
        assert_eq!(json_of("-3"), num("-3"));
        assert_eq!(json_of("3u8"), num("3"));
        assert_eq!(json_of("1_000"), num("1000"));
        assert_eq!(json_of("0xff"), num("255"));
        assert_eq!(json_of("-0"), num("0"));
        assert_eq!(json_of("9007199254740991"), num("9007199254740991"));
        assert_eq!(json_of("-9007199254740991"), num("-9007199254740991"));
        assert_eq!(json_of("0.5"), num("0.5"));
        assert_eq!(json_of("-0.5"), num("-0.5"));
        // A float literal stays a float: no integer token.
        assert_eq!(json_of("2.0"), num("2.0"));
        assert_eq!(json_of("1e3"), num("1000.0"));
        assert_eq!(json_of("1e21"), num("1e+21"));
        assert_eq!(json_of("1.5e-7"), num("1.5e-7"));
        assert_eq!(json_of("0.1f64"), num("0.1"));
        assert_eq!(json_of("\"a\\u{e9}\\n\""), text("a\u{e9}\n"));
        assert_eq!(json_of("r#\"x\"y\"#"), text("x\"y"));
        assert_eq!(json_of("(5)"), num("5"));
    }

    /// An integer literal of any size is read, as written: the type that
    /// receives it says whether it holds it. Only a number beyond the double's
    /// range, which no type holds, is refused here.
    #[test]
    fn numbers_are_refused_only_beyond_a_double() {
        for t in [
            "9007199254740992",
            "-9007199254740992",
            "18446744073709551615",
            "170141183460469231731687303715884105728",
            "-170141183460469231731687303715884105728",
            "1000000000000000000",
        ] {
            let json = json_of(t);
            assert_eq!(json, num(t), "{t}");
            assert!(matches!(&json, Json::Number(n) if n.token == Token::Integer), "{t}");
        }
        let long = "9".repeat(400);
        for t in ["1e999", "-1e999", long.as_str()] {
            let refused = to_json(&expr(t), None).err().map(|r| r.message);
            assert!(
                refused.as_deref().is_some_and(|m| m.contains("beyond the range of a double")),
                "{t}: {refused:?}"
            );
        }
    }

    /// Each form claims what Rust would read it as at its place: a suffix
    /// its type, a negated integer a signed type, a string form a string,
    /// a map form a map, each `Some` one `Option`.
    #[test]
    fn forms_claim_their_rust_types() {
        let claims = |t: &str| match read_claims(&expr(t), None) {
            Ok((_, claims)) => claims,
            Err(r) => panic!("{t}: {}", r.message),
        };
        let at = |at: &[usize], claim: Claim| Claimed { at: at.to_vec(), claim };
        let options = |p: &[usize], written: &str, inner: &str, kind: &'static str, depth: usize| {
            at(p, Claim::Options { written: written.into(), inner: inner.into(), kind, depth })
        };
        let suffix = |written: &str, suffix: &str, bare: &str| Claim::Suffix {
            written: written.into(),
            suffix: suffix.into(),
            bare: bare.into(),
        };
        assert_eq!(
            claims("5u8"),
            [at(&[], suffix("5u8", "u8", "5")), options(&[], "5u8", "5u8", "Number", 0)]
        );
        assert_eq!(
            claims("vec![5f64]"),
            [
                at(&[0], suffix("5f64", "f64", "5")),
                options(&[0], "5f64", "5f64", "Number", 0),
                options(&[], "vec![5f64]", "vec![5f64]", "List", 0),
            ]
        );
        assert_eq!(
            claims("-0"),
            [at(&[], Claim::Negated { written: "-0".into(), unsigned: "0".into() }), options(&[], "-0", "-0", "Number", 0)]
        );
        assert_eq!(
            claims("-300u16"),
            [
                at(&[], Claim::Negated { written: "-300u16".into(), unsigned: "300u16".into() }),
                at(&[], suffix("-300u16", "u16", "-300")),
                options(&[], "-300u16", "-300u16", "Number", 0),
            ]
        );
        assert_eq!(claims("0x48u16")[0], at(&[], suffix("0x48u16", "u16", "0x48")));
        assert_eq!(
            claims("\"fast\".into()"),
            [
                at(&[], Claim::Text { written: "\"fast\".into()".into(), text: "fast".into(), json: "\"fast\"".into() }),
                options(&[], "\"fast\".into()", "\"fast\".into()", "String", 0),
            ]
        );
        assert_eq!(
            claims("HashMap::new()"),
            [
                at(&[], Claim::Map { written: "HashMap::new()".into() }),
                options(&[], "HashMap::new()", "HashMap::new()", "Map", 0),
            ]
        );
        // Each place, the whole default or a list's element, claims the number
        // of `Option`s its `Some`s say, with the kind of its value: as many
        // as it is written with, none for `5`, and `None` claims an `Option`.
        assert_eq!(claims("Some(Some(1))"), [options(&[], "Some(Some(1))", "1", "Number", 2)]);
        assert_eq!(claims("(5)"), [options(&[], "(5)", "5", "Number", 0)]);
        assert_eq!(
            claims("Some(vec![Some(1), None])"),
            [
                options(&[0], "Some(1)", "1", "Number", 1),
                at(&[1], Claim::None { written: "None".into() }),
                options(&[], "Some(vec![Some(1), None])", "vec![Some(1), None]", "List", 1),
            ]
        );
        assert_eq!(
            claims("b'H'"),
            [at(&[], suffix("b'H'", "u8", "72")), options(&[], "b'H'", "b'H'", "Number", 0)]
        );
        // A byte string where the type is not seen is read, and the typed
        // check decides.
        assert_eq!(
            claims("b\"hi\""),
            [
                at(&[], Claim::ByteString { written: "b\"hi\"".into(), json: "\"aGk=\"".into() }),
                options(&[], "b\"hi\"", "b\"hi\"", "Bytes", 0),
            ]
        );
        assert_eq!(claims("[1, -2.5, None, true]").len(), 5);
        // A suffix that is no Rust number type, and a suffix on a string, are
        // refused before any type is known: no type takes them.
        for t in ["5zz", "1.5zz", "\"x\"suf", "\"x\"suf.to_string()", "String::from(\"x\"suf)", "1.5u8"] {
            assert!(to_json(&expr(t), None).is_err(), "{t}");
        }
        let refused = to_json(&expr("-true"), None).err().map(|r| r.message);
        assert!(
            refused.as_deref().is_some_and(|m| m.contains("only a number literal can be negated")),
            "{refused:?}"
        );
    }

    /// Where the compiler gives no source text (here, tokens parsed from a
    /// string), a message shows the tokens spaced as Rust is written.
    #[test]
    fn an_expression_is_shown_as_written() {
        for t in [
            "<Vec<i64>>::new()",
            "String::from(CS)",
            "- -5",
            "HashMap::new()",
            "Some(-0)",
            "vec![1, 2, 3]",
            "&[b\"x\", b\"y\"]",
            "\"x\".to_string()",
            "std::collections::BTreeMap::<String, i64>::new()",
            "a + b * -c",
            "S { a: 1 }",
            "x as u8",
        ] {
            assert_eq!(expr_text(&expr(t)), t);
        }
        assert_eq!(tidy(quote! { Some ( - 0 ) }), "Some(-0)");
        assert_eq!(tidy(quote! { {} }), "{}");
    }

    #[test]
    fn strings_nulls_and_lists() {
        for t in [
            "\"x\".to_string()",
            "\"x\".to_owned()",
            "\"x\".into()",
            "String::from(\"x\")",
            "std::string::String::from(\"x\")",
            "(\"x\").to_string()",
        ] {
            assert_eq!(json_of(t), text("x"), "{t}");
        }
        assert_eq!(json_of("String::new()"), text(""));
        for t in ["None", "Option::None", "std::option::Option::None"] {
            assert_eq!(json_of(t), Json::Null, "{t}");
        }
        assert_eq!(json_of("Some(3)"), num("3"));
        assert_eq!(json_of("Some(\"x\")"), text("x"));
        assert_eq!(json_of("Vec::new()"), Json::Array(vec![]));
        assert_eq!(json_of("Vec::<String>::new()"), Json::Array(vec![]));
        assert_eq!(json_of("vec![]"), Json::Array(vec![]));
        assert_eq!(json_of("vec![1, 2]"), Json::Array(vec![num("1"), num("2")]));
        assert_eq!(
            json_of("vec![\"a\".to_string(), String::from(\"b\")]"),
            Json::Array(vec![text("a"), text("b")])
        );
        assert_eq!(
            json_of("vec![vec![1], Vec::new()]"),
            Json::Array(vec![Json::Array(vec![num("1")]), Json::Array(vec![])])
        );
        assert_eq!(json_of("[true]"), Json::Array(vec![Json::Bool(true)]));
        assert_eq!(json_of("&[\"a\"]"), Json::Array(vec![text("a")]));
    }

    #[test]
    fn bytes() {
        let vec_u8: Type = syn::parse_str("Vec<u8>").unwrap();
        let bytes = |t: &str| to_json(&expr(t), Some(&vec_u8)).ok();
        assert_eq!(bytes("Vec::new()"), Some(text("")));
        assert_eq!(bytes("vec![]"), Some(text("")));
        assert_eq!(bytes("vec![65]"), Some(text("QQ==")));
        assert_eq!(bytes("vec![72, 105]"), Some(text("SGk=")));
        assert_eq!(bytes("vec![1, 2, 3]"), Some(text("AQID")));
        assert_eq!(bytes("vec![256]"), None);
        assert_eq!(bytes("vec![-1]"), None);
        assert_eq!(bytes("None"), Some(Json::Null));
        assert!(is_bytes(&syn::parse_str("Vec<u8>").unwrap()));
        assert!(is_bytes(&syn::parse_str("Option<Vec<u8>>").unwrap()));
        assert!(!is_bytes(&syn::parse_str("Vec<u16>").unwrap()));
        assert!(!is_bytes(&syn::parse_str("Vec<String>").unwrap()));
        for ty in [
            "Bytes",
            "caravan_rpc::Bytes",
            "::caravan_rpc::codec::Bytes",
            "Option<Bytes>",
        ] {
            let ty: Type = syn::parse_str(ty).unwrap();
            assert!(is_bytes(&ty));
        }
        // A bare `Bytes` may be the author's type of that name (an alias of
        // `String`, of `Vec<i64>`): a list form of bytes there is read as
        // bytes and claimed so, one that is not is read as a list, and a
        // string form is a string.
        let bare: Type = syn::parse_str("Bytes").unwrap();
        let named = |t: &str| read_claims(&expr(t), Some(&bare)).ok().unwrap();
        let (json, claims) = named("vec![1, 2]");
        assert_eq!(json, text("AQI="));
        assert!(claims.contains(&Claimed {
            at: vec![],
            claim: Claim::NamedBytes { written: "vec![1, 2]".into(), list: "[1,2]".into() }
        }));
        let (json, claims) = named("[300, 2]");
        assert_eq!(json, Json::Array(vec![num("300"), num("2")]));
        assert!(!claims.iter().any(|c| matches!(c.claim, Claim::NamedBytes { .. })));
        let (json, claims) = named("String::from(\"x\")");
        assert_eq!(json, text("x"));
        assert!(!claims.iter().any(|c| matches!(c.claim, Claim::NamedBytes { .. })));
        assert!(claims.iter().any(|c| matches!(&c.claim, Claim::Options { kind: "String", .. })));
        let caravan: Type = syn::parse_str("caravan_rpc::Bytes").unwrap();
        let (_, claims) = read_claims(&expr("vec![1, 2]"), Some(&caravan)).ok().unwrap();
        assert!(!claims.iter().any(|c| matches!(c.claim, Claim::NamedBytes { .. })));
    }

    /// A list form at a type written `Bytes` has two readings, bytes and a
    /// list, whatever its values; the type it was read as bytes at is kept,
    /// for its kind to choose. A form of one reading has one.
    #[test]
    fn a_list_at_a_type_named_bytes_is_read_both_ways() {
        let readings = |t: &str, ty: &str| {
            let ty: Type = syn::parse_str(ty).unwrap();
            let r = read_readings(&expr(t), Some(&ty)).ok().unwrap();
            let named = |c: &[Claimed]| c.iter().any(|c| matches!(c.claim, Claim::NamedBytes { .. }));
            let first = (r.first.0.clone(), named(&r.first.1));
            let as_list = r.as_list.map(|((json, claims), named_ty)| {
                (json, named(&claims), quote::quote! { #named_ty }.to_string())
            });
            (first, as_list)
        };
        let list = |items: &[&str]| Json::Array(items.iter().map(|i| num(i)).collect());
        for (form, ty, bytes, as_list) in [
            ("vec![72, 105]", "Bytes", text("SGk="), list(&["72", "105"])),
            ("[72, 105]", "&Bytes", text("SGk="), list(&["72", "105"])),
            ("Vec::new()", "Bytes", text(""), list(&[])),
            ("vec![]", "Bytes", text(""), list(&[])),
            ("Some(vec![72])", "Option<Bytes>", text("SA=="), list(&["72"])),
            ("vec![vec![72]]", "Vec<Bytes>", Json::Array(vec![text("SA==")]), Json::Array(vec![list(&["72"])])),
        ] {
            let (first, second) = readings(form, ty);
            assert_eq!(first, (bytes, true), "{form} at {ty}");
            assert_eq!(second, Some((as_list, false, "Bytes".to_string())), "{form} at {ty}");
        }
        // A value no byte holds: where the type is bytes, refused for that
        // byte, told as at `caravan_rpc::Bytes`, with the byte advised where
        // one corrects the whole default; where it is a list, a list.
        let not_bytes = |t: &str, ty: &str| {
            let ty: Type = syn::parse_str(ty).unwrap();
            let r = read_readings(&expr(t), Some(&ty)).ok().unwrap();
            let told = r.first.1.iter().find_map(|c| match &c.claim {
                Claim::NotBytes { told, advised } => Some((c.at.clone(), told.clone(), advised.clone())),
                _ => None,
            });
            let as_list = r.as_list.map(|((json, claims), _)| (json, claims.len()));
            (told, as_list.map(|(json, _)| json))
        };
        let full = |t: &str, ty: &str| {
            let ty: Type = syn::parse_str(ty).unwrap();
            to_json(&expr(t), Some(&ty)).err().map(|r| r.message)
        };
        for (form, ty, written, at) in [
            ("vec![300, 2]", "Bytes", "caravan_rpc::Bytes", vec![]),
            ("vec![-1]", "&Bytes", "&caravan_rpc::Bytes", vec![]),
            ("vec![5u16]", "Bytes", "caravan_rpc::Bytes", vec![]),
            ("vec![300u16]", "Bytes", "caravan_rpc::Bytes", vec![]),
            ("Some(vec![5u16])", "Option<Bytes>", "Option<caravan_rpc::Bytes>", vec![]),
            ("vec![vec![300, 2]]", "Vec<Bytes>", "Vec<caravan_rpc::Bytes>", vec![0]),
        ] {
            let (told, as_list) = not_bytes(form, ty);
            let (claimed_at, told, advised) = told.unwrap_or_else(|| panic!("{form} at {ty}"));
            assert_eq!(claimed_at, at, "{form} at {ty}");
            let shown = if advised.is_empty() { told } else { advised };
            assert_eq!(Some(shown), full(form, written), "{form} at {ty}");
            assert!(as_list.is_some(), "{form} at {ty}");
        }
        assert_eq!(
            not_bytes("vec![300, 2]", "Bytes").1,
            Some(list(&["300", "2"]))
        );
        // A string form, and a list form at a type written otherwise.
        assert_eq!(readings("\"x\"", "Bytes").1, None);
        assert_eq!(readings("vec![72]", "caravan_rpc::Bytes").1, None);
        assert_eq!(readings("vec![72]", "Vec<i64>").1, None);
    }

    /// A wrong byte is told by its index and its value first. The byte that
    /// corrects it is advised only where one byte does (the value fits), it
    /// is the one wrong byte, and the list is the whole default at a type
    /// written as bytes: there, that byte is the whole correction.
    #[test]
    fn a_wrong_byte_is_told_by_its_value_and_corrected_only_whole() {
        let refused = |t: &str, ty: &str| {
            let ty: Type = syn::parse_str(ty).unwrap();
            match to_json(&expr(t), Some(&ty)) {
                Ok(json) => panic!("{t}: read as {json:?}"),
                Err(r) => r.message,
            }
        };
        assert_eq!(
            refused("vec![300u16]", "Vec<u8>"),
            "the byte at `[0]` is 300, written `300u16`, and a byte is a `u8`, an integer from 0 to 255"
        );
        assert_eq!(
            refused("vec![72u16]", "Vec<u8>"),
            "the byte at `[0]` is written `72u16`, a `u16` literal, and a byte is a `u8`; write `72`"
        );
        assert_eq!(
            refused("&[72, Some(105)]", "&[u8]"),
            "the byte at `[1]` is written `Some(105)`, under `Some`, and a byte is a `u8`, which is no `Option`; write `105`"
        );
        assert_eq!(
            refused("vec![-0]", "caravan_rpc::Bytes"),
            "the byte at `[0]` is written `-0`, a negated integer, and a byte is a `u8`, which is unsigned; write `0`"
        );
        // Two wrong bytes, or a list that is not the whole default at a type
        // written as bytes: the facts alone.
        for (t, ty) in [
            ("vec![72u16, 300]", "Vec<u8>"),
            ("vec![72u16, 1 + 2]", "Vec<u8>"),
            ("Some(vec![72u16])", "Option<Vec<u8>>"),
            ("vec![72u16]", "Option<Vec<u8>>"),
            ("vec![72u16]", "&Option<Vec<u8>>"),
            ("vec![vec![72u16]]", "Vec<Vec<u8>>"),
        ] {
            let message = refused(t, ty);
            assert!(message.contains("`72u16`, a `u16` literal") && !message.contains("write"), "{t}: {message}");
        }
        assert_eq!(
            refused("vec![None]", "Vec<u8>"),
            "the byte at `[0]` is `None`, and a byte is a `u8`, which is no `Option`"
        );
        assert_eq!(
            refused("vec![-1]", "Vec<u8>"),
            "the byte at `[0]` is -1, written `-1`, and a byte is a `u8`, an integer from 0 to 255"
        );
    }

    /// Bytes are found by the type at each place of the default: a borrowed
    /// parameter, and a list or an `Option` of bytes at any depth.
    #[test]
    fn bytes_at_depth_and_behind_a_reference() {
        let at = |t: &str, ty: &str| {
            let ty: Type = syn::parse_str(ty).unwrap();
            to_json(&expr(t), Some(&ty)).ok()
        };
        assert_eq!(at("&[72, 105]", "&[u8]"), Some(text("SGk=")));
        assert_eq!(at("&[]", "&[u8]"), Some(text("")));
        assert_eq!(at("vec![72, 105]", "&Vec<u8>"), Some(text("SGk=")));
        assert_eq!(at("Some(&[65])", "Option<&[u8]>"), Some(text("QQ==")));
        assert_eq!(at("None", "Option<&[u8]>"), Some(Json::Null));
        assert_eq!(
            at("&[&[72, 105], &[]]", "&[&[u8]]"),
            Some(Json::Array(vec![text("SGk="), text("")]))
        );
        assert_eq!(
            at("vec![vec![65], Vec::new()]", "Vec<Vec<u8>>"),
            Some(Json::Array(vec![text("QQ=="), text("")]))
        );
        assert_eq!(
            at("vec![Some(vec![65]), None]", "Vec<Option<Vec<u8>>>"),
            Some(Json::Array(vec![text("QQ=="), Json::Null]))
        );
        assert_eq!(
            at("&[1, 2]", "&[u16]"),
            Some(Json::Array(vec![num("1"), num("2")]))
        );
    }

    #[test]
    fn other_expressions_are_refused() {
        for t in [
            "i64::MAX",
            "CONST",
            "Default::default()",
            "String::default()",
            "format!(\"x\")",
            "\"x\".to_uppercase()",
            "'a'",
            "1 + 2",
            "--1",
            "- \"x\"",
            "Some(None)",
            "vec![0; 3]",
            "HashMap::with_capacity(1)",
            "x.to_string()",
            "\"x\".to_string().clone()",
            "if true { 1 } else { 2 }",
        ] {
            let refused = to_json(&expr(t), None);
            assert!(refused.is_err(), "{t} was accepted");
            if let Err(r) = refused {
                let says = r.message.contains("a literal")
                    || r.message.contains("only a number literal can be negated")
                    || r.message.contains("Some(None)")
                    || r.message.contains("vec![x; n]");
                assert!(says, "{t}: {}", r.message);
            }
        }
    }

    #[test]
    fn numbers_are_compared_by_value() {
        assert!(same(&num("1"), &num("1")));
        assert!(same(&num("2"), &json_of("2.0")));
        assert!(same(&num("0.1"), &json_of("0.1")));
        assert!(same(&num("1e+21"), &json_of("1e21")));
        assert!(same(&num("0"), &json_of("-0.0")));
        assert!(!same(&num("1"), &json_of("2")));
        assert!(!same(&num("0.1"), &json_of("0.10000000000000002")));
        assert!(!same(&num("1"), &text("1")));
    }

    #[test]
    fn objects_ignore_member_order() {
        let a = Json::Object(vec![("a".into(), num("1")), ("b".into(), Json::Null)]);
        let b = Json::Object(vec![("b".into(), Json::Null), ("a".into(), num("1"))]);
        assert!(same(&a, &b));
        let c = Json::Object(vec![("a".into(), num("2")), ("b".into(), Json::Null)]);
        assert!(!same(&a, &c));
        let d = Json::Object(vec![("a".into(), num("1"))]);
        assert!(!same(&a, &d));
    }

    /// Negative zero is read apart from zero, with its token kind: a Rust
    /// float literal is no integer token (`-0.0`), the Rust integer `-0` is
    /// the integer 0, and JSON keeps its spelling, `-0` an integer token and
    /// `-0.0` none. Which of them a type takes is the typed check's to say.
    #[test]
    fn negative_zero() {
        for t in ["-0.0", "-0e0", "-0.0f32", "-(0.0)", "Some(-0.0)", "-0f64"] {
            let json = json_of(t);
            assert_eq!(json, num("-0.0"), "{t}");
            assert!(matches!(&json, Json::Number(n) if n.token == Token::Fraction && n.value().is_sign_negative()), "{t}");
        }
        // A literal token that carries its sign, as an attribute may pass it.
        let signed = Lit::Float(syn::LitFloat::new("-0.0", Span::call_site()));
        assert_eq!(literal(&signed, false, &mut Cx::default()).ok(), Some(num("-0.0")));
        let signed = Lit::Float(syn::LitFloat::new("-0.5", Span::call_site()));
        assert_eq!(literal(&signed, false, &mut Cx::default()).ok(), Some(num("-0.5")));
        assert_eq!(json_of("vec![0.5, -0.0]"), Json::Array(vec![num("0.5"), num("-0.0")]));
        assert_eq!(json_of("0.0"), num("0.0"));
        assert_eq!(json_of("-0"), num("0"));
        for spelled in ["-0", "-0.0", "-0e0", "-0E+0", "-0.00"] {
            let Ok(Json::Number(n)) = parse_json(spelled) else {
                panic!("{spelled}");
            };
            assert_eq!(n.text, spelled);
            assert_eq!(n.token == Token::Integer, spelled == "-0", "{spelled}");
            assert!(n.value().is_sign_negative());
        }
        assert_eq!(
            parse_json("{\"a\": [-0]}").unwrap(),
            Json::Object(vec![("a".into(), Json::Array(vec![num("-0")]))])
        );
        assert!(same(&num("-0"), &num("0")));
        assert!(same(&num("-0.0"), &num("0")));
    }

    /// The tie the format's spelling breaks toward the even digit.
    #[test]
    fn a_literal_halfway_between_two_spellings() {
        assert_eq!(json_of("1000000000000000.25"), num("1000000000000000.2"));
        assert_eq!(json_of("-1000000000000000.25"), num("-1000000000000000.2"));
        assert!(same(&num("1000000000000000.2"), &json_of("1000000000000000.25")));
        assert!(same(&num("1000000000000000.3"), &json_of("1000000000000000.25")));
        // In JSON, each spelling is the double nearest it, as the file's is.
        assert_eq!(parse_json("1000000000000000.2").unwrap(), num("1000000000000000.2"));
        assert!(same(&parse_json("1000000000000000.25").unwrap(), &num("1000000000000000.2")));
        assert!(same(&parse_json("1000000000000000.3").unwrap(), &num("1000000000000000.2")));
    }

    #[test]
    fn es_number_spells_as_ecmascript() {
        for (v, want) in [
            (1.0, "1"),
            (-1.0, "-1"),
            (0.0, "0"),
            (-0.0, "0"),
            (0.1, "0.1"),
            (0.5, "0.5"),
            (123.456, "123.456"),
            (1e21, "1e+21"),
            (1e20, "100000000000000000000"),
            (1.5e21, "1.5e+21"),
            (1e-6, "0.000001"),
            (1e-7, "1e-7"),
            (1.5e-7, "1.5e-7"),
            (9007199254740991.0, "9007199254740991"),
            (0.30000000000000004, "0.30000000000000004"),
            (5e-324, "5e-324"),
            (1.7976931348623157e308, "1.7976931348623157e+308"),
        ] {
            assert_eq!(es_number(v), want, "{v:e}");
        }
    }

    #[test]
    fn json_text_reads_and_writes() {
        let v = parse_json(" {\"b\": [1, 2.5, null, true], \"a\": \"x\\u00e9\\ud83d\\ude00\\n\"} ")
            .unwrap();
        assert_eq!(
            v,
            Json::Object(vec![
                (
                    "b".into(),
                    Json::Array(vec![num("1"), num("2.5"), Json::Null, Json::Bool(true)])
                ),
                ("a".into(), text("x\u{e9}\u{1f600}\n")),
            ])
        );
        assert_eq!(
            json_text(&v),
            "{\"b\":[1,2.5,null,true],\"a\":\"x\u{e9}\u{1f600}\\n\"}"
        );
        assert_eq!(json_text(&text("\u{1}\"\\")), "\"\\u0001\\\"\\\\\"");
    }

    #[test]
    fn json_attr_text_is_checked() {
        for bad in [
            "",
            "{",
            "[1,]",
            "{\"a\":1,\"a\":2}",
            "01",
            "1.",
            ".5",
            "\"a",
            "\"\\x\"",
            "\"\\ud800\"",
            "\"a\nb\"",
            "nul",
            "1 2",
            "NaN",
            "1e999",
            "-1e999",
        ] {
            assert!(parse_json(bad).is_err(), "{bad:?} was accepted");
        }
        for good in [
            "0", "-0", "-1", "0.5", "1e-7", "1.5e+300", "1e+21", "[]", "{}", "\"\"", "[[[]]]", "null",
        ] {
            assert!(parse_json(good).is_ok(), "{good:?} was refused");
        }
        // Every JSON spelling of a finite number is read, as written: whether
        // it suits the place is the type's to say.
        for (spelled, value) in [
            ("1.0", 1.0),
            ("1e3", 1000.0),
            ("1E3", 1000.0),
            ("1.50", 1.5),
            ("0.10", 0.1),
            ("1e2", 100.0),
            ("1e+21", 1e21),
            ("1e21", 1e21),
            ("9007199254740992", 9007199254740992.0),
            ("1000000000000000000", 1e18),
            ("100000000000000000000000", 1e23),
            ("-100000000000000000000000", -1e23),
            ("5e-324", 5e-324),
            ("0.0", 0.0),
            ("0e0", 0.0),
        ] {
            assert_eq!(parse_json(spelled), Ok(num(spelled)), "{spelled}");
            assert!(same(&num(spelled), &num(&es_number(value))), "{spelled}");
        }
        assert_eq!(
            parse_json("{\"rate\":1000000000000000000}"),
            Ok(Json::Object(vec![("rate".into(), num("1000000000000000000"))]))
        );
        let deep = format!("{}{}", "[".repeat(101), "]".repeat(101));
        assert!(parse_json(&deep).is_err());
        let ok = format!("{}{}", "[".repeat(100), "]".repeat(100));
        assert!(parse_json(&ok).is_ok());
    }

    /// The JSON form is recorded as the JSON form; an expression of any
    /// shape, the one a JSON form once became among them, is an expression,
    /// read as one: a described wagon refuses it as no form the check reads.
    #[test]
    fn json_attr_is_recorded_as_the_json_form() {
        let attr: syn::Attribute = syn::parse_quote! { #[default(json = "{\"a\": 1}")] };
        let syn::Meta::List(list) = &attr.meta else {
            panic!("a list");
        };
        let lit = json_attr(list).unwrap();
        assert_eq!(lit.value(), "{\"a\": 1}");
        assert_eq!(
            read_default(&DefaultAttr::Json(lit), None)
                .ok()
                .map(|r| (r.first.0, r.first.1.len(), r.as_list.is_none())),
            Some((Json::Object(vec![("a".into(), num("1"))]), 0, true))
        );
        for t in [
            "::core::result::Result::expect(::caravan_rpc::codec::from_wire_str(\"[72,105]\"), \"m\")",
            "core::result::Result::expect(caravan_rpc::codec::from_wire_str(\"[72,105]\"), \"m\")",
            "(core::result::Result::expect(caravan_rpc::codec::from_wire_str(\"{}\"), \"m\"))",
        ] {
            let refused = read_default(&DefaultAttr::Rust(expr(t)), None).err().map(|r| r.message);
            assert!(
                refused.as_deref().is_some_and(|m| m.contains("is not a form this check can read")),
                "{t}: {refused:?}"
            );
        }
        let bad: syn::Attribute = syn::parse_quote! { #[default(json = "{")] };
        let syn::Meta::List(list) = &bad.meta else {
            panic!("a list");
        };
        assert!(json_attr(list).is_err());
        let other: syn::Attribute = syn::parse_quote! { #[default(value = "1")] };
        let syn::Meta::List(list) = &other.meta else {
            panic!("a list");
        };
        assert!(json_attr(list).is_err());
    }

    fn ty(kind: Kind, nullable: bool) -> model::Type {
        model::Type { kind, nullable }
    }

    /// Writing a default in Rust and reading it back gives the same value.
    #[test]
    fn rust_forms_read_back() {
        let list = |k: Kind| Kind::List(Box::new(ty(k, false)));
        let cases: Vec<(Json, model::Type)> = vec![
            (Json::Bool(true), ty(Kind::Boolean, false)),
            (num("0"), ty(Kind::Integer, false)),
            (num("-42"), ty(Kind::Integer, false)),
            (num("9007199254740991"), ty(Kind::Integer, false)),
            (num("1"), ty(Kind::Number, false)),
            (num("-1.5"), ty(Kind::Number, false)),
            (num("0.1"), ty(Kind::Number, false)),
            (num("1e+21"), ty(Kind::Number, false)),
            (num("1.5e-7"), ty(Kind::Number, false)),
            (text("hi \"there\"\n\u{e9}"), ty(Kind::String, false)),
            (text(""), ty(Kind::String, false)),
            (Json::Null, ty(Kind::String, true)),
            (text("x"), ty(Kind::String, true)),
            (num("3"), ty(Kind::Integer, true)),
            (Json::Array(vec![]), ty(list(Kind::String), false)),
            (
                Json::Array(vec![text("a"), text("b")]),
                ty(list(Kind::String), false),
            ),
            (
                Json::Array(vec![Json::Array(vec![num("1")]), Json::Array(vec![])]),
                ty(Kind::List(Box::new(ty(list(Kind::Integer), false))), false),
            ),
        ];
        for (json, ty) in cases {
            match rust_form(&json, &ty) {
                DefaultForm::Expr(tokens) => {
                    let e: Expr = syn::parse2(tokens.clone())
                        .unwrap_or_else(|e| panic!("{json:?}: {tokens}: {e}"));
                    let back = to_json(&e, None)
                        .unwrap_or_else(|r| panic!("{json:?}: {tokens}: {}", r.message));
                    assert!(same(&back, &json), "{json:?} -> {tokens} -> {back:?}");
                }
                DefaultForm::Json(t) => panic!("{json:?} should be an expression, got JSON {t}"),
            }
        }
    }

    #[test]
    fn other_values_are_written_as_json() {
        let cases: Vec<(Json, model::Type)> = vec![
            (text("visible"), ty(Kind::Ref("Status".into()), false)),
            (
                Json::Object(vec![("a".into(), num("1"))]),
                ty(Kind::Map(Box::new(ty(Kind::Integer, false))), false),
            ),
            (text("QQ=="), ty(Kind::Bytes, false)),
            (
                Json::Array(vec![text("visible")]),
                ty(
                    Kind::List(Box::new(ty(Kind::Ref("Status".into()), false))),
                    false,
                ),
            ),
        ];
        for (json, ty) in cases {
            match rust_form(&json, &ty) {
                DefaultForm::Json(t) => assert_eq!(parse_json(&t).unwrap(), json),
                DefaultForm::Expr(e) => panic!("{json:?}: {e}"),
            }
        }
    }
}
