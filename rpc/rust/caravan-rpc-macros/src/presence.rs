//! The presence check in a described wagon's generated decoders: a field the
//! description lists in `required` must be present, as a value or, when it may
//! be null, as `null` (`wire/interface.md` §5), in each argument the server
//! handler decodes and in each result the client decodes.
//!
//! Each hook takes how the expansion builds the decoding, given the decoding
//! function to call (an expression of type
//! `Result<T, caravan_rpc::codec::CodecError>` that calls it once), and
//! returns the decoding built with the codec's `from_wire_str`, or a block
//! that holds the description's graph of the value as `static` items
//! (`caravan_rpc::__macro_support::presence`) and builds the decoding with a
//! function that calls `presence::decode` with the graph instead. The codec
//! checks the graph in its one decoding pass. Nothing the expansion built is
//! searched for a path: the function is passed in.
//!
//! The decoding is left unchanged for a wagon with no description, in an
//! export build (where the file may be missing or stale), and where the value
//! cannot hold a struct with a required field. The build-time checks
//! (`crate::check`) prove that the description and the Rust types agree, so
//! the graph is built from the description alone and names no Rust type.
//!
//! The graph is built with loops and a work list, never by recursing over a
//! type's nesting: a named type is emitted once, as a `static` that the
//! places reaching it refer to, so recursive types are cycles of references.

use std::collections::{HashMap, HashSet, VecDeque};

use proc_macro2::{Ident, Span, TokenStream as TokenStream2};
use quote::{format_ident, quote};

use crate::anchor::{Described, Mode};
use crate::description::model::{Description, Kind, NamedForm, Type};
use crate::expand::{MethodSpec, ParamSpec, codec_decode};

/// The decoding of argument `param` of `method` in the server handler:
/// `decode` builds it, given the decoding function to call.
pub(crate) fn argument(
    described: Option<&Described>,
    method: &MethodSpec,
    param: &ParamSpec,
    decode: impl FnOnce(&TokenStream2) -> TokenStream2,
) -> TokenStream2 {
    let Some(desc) = checked(described) else {
        return decode(&codec_decode());
    };
    let ty = desc
        .methods
        .iter()
        .find(|m| m.name == method.wire_name)
        .and_then(|m| m.params.iter().find(|p| p.name == param.wire_name))
        .map(|p| &p.schema);
    wrap(desc, ty, decode)
}

/// The decoding of `method`'s result in the client: `decode` builds it,
/// given the decoding function to call.
pub(crate) fn result(
    described: Option<&Described>,
    method: &MethodSpec,
    decode: impl FnOnce(&TokenStream2) -> TokenStream2,
) -> TokenStream2 {
    let Some(desc) = checked(described) else {
        return decode(&codec_decode());
    };
    let ty = desc
        .methods
        .iter()
        .find(|m| m.name == method.wire_name)
        .and_then(|m| m.result.as_ref());
    wrap(desc, ty, decode)
}

/// The description a check build holds; `None` for a wagon with no
/// description and in an export build.
fn checked(described: Option<&Described>) -> Option<&Description> {
    let described = described?;
    if described.mode == Mode::Export {
        return None;
    }
    described.description.as_ref()
}

/// The decoding `decode` builds, made to check the value against `ty`'s
/// graph.
fn wrap(
    desc: &Description,
    ty: Option<&Type>,
    decode: impl FnOnce(&TokenStream2) -> TokenStream2,
) -> TokenStream2 {
    // A method or parameter the description does not have is reported by the
    // build-time checks; its decoding stays as it is.
    let Some(ty) = ty else {
        return decode(&codec_decode());
    };
    let mut graph = Graph::new(desc);
    let Some(root) = graph.place(ty) else {
        return decode(&codec_decode());
    };
    graph.follow();

    let decoder = Ident::new("__caravan_presence_decode", Span::mixed_site());
    let decoding = decode(&quote! { #decoder });
    let sdk = quote! { ::caravan_rpc::__macro_support };
    let items = graph.items;
    quote! {
        {
            #(#items)*
            fn #decoder<__CaravanT: #sdk::serde::de::DeserializeOwned>(
                raw: &str,
            ) -> ::std::result::Result<__CaravanT, ::caravan_rpc::codec::CodecError> {
                #sdk::presence::decode::<__CaravanT>(raw, &#root)
            }
            #decoding
        }
    }
}

/// The graph of one value: `static` items, emitted with a work list.
struct Graph<'d> {
    desc: &'d Description,
    /// The `$defs` structs that can hold a struct with a required field,
    /// themselves included.
    relevant: HashSet<&'d str>,
    /// The `static` node of each `$defs` struct reached so far.
    structs: HashMap<&'d str, Ident>,
    /// Structs reached whose items are not emitted yet.
    queue: VecDeque<&'d str>,
    items: Vec<TokenStream2>,
    next: usize,
}

impl<'d> Graph<'d> {
    fn new(desc: &'d Description) -> Self {
        Graph {
            desc,
            relevant: relevant(desc),
            structs: HashMap::new(),
            queue: VecDeque::new(),
            items: Vec::new(),
            next: 0,
        }
    }

    fn ident(&mut self) -> Ident {
        let id = format_ident!(
            "__CARAVAN_PRESENCE_{}",
            self.next,
            span = Span::mixed_site()
        );
        self.next += 1;
        id
    }

    /// The `static` node of a place of type `ty`, or `None` when the place
    /// cannot hold a struct with a required field. List and map levels are
    /// counted with a loop.
    fn place(&mut self, ty: &'d Type) -> Option<Ident> {
        let sdk = quote! { ::caravan_rpc::__macro_support::presence };
        let mut levels = Vec::new();
        let mut current = ty;
        let name = loop {
            match &current.kind {
                Kind::List(inner) => {
                    levels.push(quote! { List });
                    current = inner;
                }
                Kind::Map(inner) => {
                    levels.push(quote! { Map });
                    current = inner;
                }
                Kind::Ref(name) => break name.as_str(),
                Kind::Boolean | Kind::Integer | Kind::Number | Kind::String | Kind::Bytes => {
                    return None;
                }
            }
        };
        if !self.relevant.contains(name) {
            return None;
        }
        let mut node = match self.structs.get(name) {
            Some(id) => id.clone(),
            None => {
                let id = self.ident();
                self.structs.insert(name, id.clone());
                self.queue.push_back(name);
                id
            }
        };
        while let Some(level) = levels.pop() {
            let id = self.ident();
            self.items.push(quote! {
                static #id: #sdk::Node = #sdk::Node::#level(&#node);
            });
            node = id;
        }
        Some(node)
    }

    /// Emit every struct reached, once each, until none is left.
    fn follow(&mut self) {
        let sdk = quote! { ::caravan_rpc::__macro_support::presence };
        while let Some(name) = self.queue.pop_front() {
            let node = self.structs[name].clone();
            let Some(NamedForm::Struct(fields)) = self.desc.named_type(name).map(|t| &t.form)
            else {
                continue;
            };
            let mut entries = Vec::new();
            for f in fields {
                let value = match self.place(&f.ty) {
                    Some(id) => quote! { ::core::option::Option::Some(&#id) },
                    None => quote! { ::core::option::Option::None },
                };
                let (wire, required) = (&f.name, f.required);
                entries.push(quote! {
                    #sdk::Field { wire: #wire, required: #required, value: #value }
                });
            }
            let data = self.ident();
            self.items.push(quote! {
                static #data: #sdk::Struct = #sdk::Struct {
                    name: #name,
                    fields: &[#(#entries),*],
                };
                static #node: #sdk::Node = #sdk::Node::Struct(&#data);
            });
        }
    }
}

/// The `$defs` structs that have a required field or a field whose type can
/// reach one: a fixed point over the description's named types, with loops.
fn relevant(desc: &Description) -> HashSet<&str> {
    let mut relevant: HashSet<&str> = HashSet::new();
    for t in &desc.types {
        if let NamedForm::Struct(fields) = &t.form
            && fields.iter().any(|f| f.required)
        {
            relevant.insert(&t.name);
        }
    }
    loop {
        let mut grew = false;
        for t in &desc.types {
            if relevant.contains(t.name.as_str()) {
                continue;
            }
            if let NamedForm::Struct(fields) = &t.form
                && fields
                    .iter()
                    .any(|f| base_ref(&f.ty).is_some_and(|r| relevant.contains(r)))
            {
                relevant.insert(&t.name);
                grew = true;
            }
        }
        if !grew {
            return relevant;
        }
    }
}

/// The named type `ty` holds under its list and map levels, if any.
fn base_ref(ty: &Type) -> Option<&str> {
    let mut current = ty;
    loop {
        match &current.kind {
            Kind::List(inner) | Kind::Map(inner) => current = inner,
            Kind::Ref(name) => return Some(name),
            _ => return None,
        }
    }
}
