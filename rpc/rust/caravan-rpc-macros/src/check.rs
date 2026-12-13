//! From a description and a `#[wagon]` trait: the finite set of build-time
//! checks that the trait and every type it reaches agree with the file.
//!
//! Some checks are made here, on the trait's tokens: the interface name, the
//! method set, each method's parameter names and order, which parameters have
//! a default, whether a method returns anything, and the depth limit. A
//! default's value is compared by [`crate::defaults`].
//!
//! The rest are emitted as items, because a macro sees a signature's tokens,
//! not the fields of the types it names. Each struct and enum with
//! `#[derive(WireShape)]` states its immediate fields' names and types as
//! associated items (`caravan_rpc::__macro_support::shape`). Starting from the
//! types the signatures name, the checks follow those associated types through
//! the file's `$defs`:
//!
//! - at each place, a `const` check of the wire kind and whether it may be
//!   null, and at a struct or an enum, of its field names and presence or its
//!   values;
//! - the first place that reaches a `$defs` entry binds it to the Rust type
//!   found there, and the entry's fields are followed from that type, once;
//! - every later place that reaches the entry, a back edge of a cycle
//!   included, is a type-equality check against the bound type: a trait bound
//!   that holds only when the two types are the same.
//!
//! Each entry is followed once, so the checks are finite for recursive and
//! mutually recursive types, and a type reached only through another is
//! checked without being imported beside the wagon. Nothing walks a type's
//! nesting recursively: the description's types are counted and followed with
//! loops, and a path deeper than [`MAX_DEPTH`] is refused before anything is
//! emitted for it.
//!
//! A parameter's or a result's checks start from the type the codec carries
//! ([`crate::expand::ParamSpec::wire_ty`]), in which each `Vec<u8>` the
//! codec carries as bytes is `caravan_rpc::codec::Bytes`, so what the checks
//! accept is what goes on the wire. Two more kinds of check close the gap
//! between a description and what Serde does with a Rust type:
//!
//! - a `Vec<u8>` the codec does not carry as bytes (behind a `Box` or a type
//!   alias) is refused in a parameter or a result, in every build of a
//!   described wagon, an export build included; `#[derive(WireShape)]` and
//!   `#[derive(WagonError)]` refuse one in a field or in details the same way
//!   (`WireType::RAW_BYTES`);
//! - each number of a parameter's default is checked against the Rust type
//!   that receives it, followed through the same associated types
//!   (`WireType::NUMERIC`): a `u8` cannot hold `300`, nor an `f32` `0.1`
//!   exactly, and no float may default to negative zero, since a call that
//!   leaves the argument out is given the default. This check
//!   ([`default_checks`]) reads no file: an export makes the same one before
//!   it writes, so an export never writes a default the next ordinary build
//!   refuses.

use std::collections::{HashMap, VecDeque};
use std::fmt;

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::{format_ident, quote, quote_spanned};
use syn::spanned::Spanned;
use syn::{FnArg, GenericArgument, Ident, ItemTrait, PathArguments, ReturnType, TraitItem, Type};

use crate::anchor::{Described, Mode};
use crate::args;
use crate::defaults;
use crate::description::model::{self, Description, Json, Kind, NamedForm};
use crate::expand::{MethodSpec, ParamSpec, unraw_ident_string};

/// The most levels a path may nest in Rust typed bindings. A path starts at a
/// parameter, a result or an error's details and follows the fields of every
/// struct it reaches; each list, map and nullable level along it counts one,
/// and so does each struct it enters. A field that refers back to a struct
/// already on the path enters it once more and ends the path there; an enum
/// ends it and is not counted.
///
/// A description may nest deeper (the format allows 256) and stays valid; this
/// SDK refuses to bind it. The limit is set where every such path still
/// builds and calls under rustc's default settings: the server handler holds
/// decoded arguments across an `await`, and rustc proves them `Send` one
/// level at a time against its default recursion limit. A `HashMap` level
/// costs that proof the most, about four steps, and a struct about one, so a
/// path counted at this limit builds whatever mix of containers and structs
/// it is made of. A wagon with no description is not counted.
pub(crate) const MAX_DEPTH: usize = 30;

/// The most field steps the exact count of [`deep_paths`] takes over one
/// description. A recursive group of structs can hold more simple paths than
/// any search can visit; past this budget, a group still to be counted is
/// bounded instead (see [`Paths::bound`]).
const SEARCH_STEPS: usize = 1_000_000;

/// What the checks are made from.
pub(crate) struct Input<'a> {
    pub(crate) described: Option<&'a Described>,
    /// The interface name on the wire.
    pub(crate) interface: &'a str,
    pub(crate) trait_ident: &'a Ident,
    pub(crate) methods: &'a [MethodSpec],
}

/// The checks of a described wagon, or nothing for a wagon with no
/// description and in an export build.
pub(crate) fn emit(input: &Input<'_>) -> syn::Result<TokenStream2> {
    let Some(described) = input.described else {
        return Ok(quote! {});
    };
    // Bytes the codec does not carry as bytes are refused in every build of
    // a described wagon, an export build included: the check needs no file,
    // and an export would otherwise describe as bytes what Serde writes as a
    // list of integers.
    let bytes = serde_bytes(input.methods);
    if described.mode == Mode::Export {
        return Ok(wrap(bytes));
    }
    let Some(desc) = &described.description else {
        return Ok(wrap(bytes));
    };
    let file = described.file();
    let mut faults = Faults::default();

    // The depth limit was checked before the trait was parsed
    // (`refuse_deep`).
    let pairs = pair_methods(&file, desc, input, &mut faults);
    let mut walk = Walk::new(&file, desc);
    if faults.0.is_none() {
        for (spec, method) in &pairs {
            walk.method(spec, method);
        }
        walk.follow_named_types();
        faults.extend(std::mem::take(&mut walk.faults));
    }

    // A file whose interface name is not this trait's. The Rust types the
    // signatures name are compared with the file's by the checks emitted
    // below, which rustc makes after this macro has run. When the name is the
    // only thing this macro finds, those checks are emitted beside the error,
    // so this build reports what they find too, and the message promises
    // nothing of them. Otherwise the file may describe another interface, and
    // that is stated.
    if desc.name != input.interface {
        if faults.0.is_none() {
            let message = format!(
                "{file}: the file describes the interface {:?}, and this trait's interface name is {:?}; with `name = {:?}` in its `#[wagon(...)]`, this trait is that interface; its methods and parameters agree with the file's, and the Rust types they name are compared with the file's by the checks this build makes beside this error",
                desc.name, input.interface, desc.name
            );
            let error = syn::Error::new_spanned(input.trait_ident, message).to_compile_error();
            let mut items = bytes;
            items.extend(walk.items);
            let checks = wrap(items);
            return Ok(quote! { #error #checks });
        }
        let message = format!(
            "{file}: the file describes the interface {:?}, and this trait's interface name is {:?}; the two differ in more than the name, as the other errors here state",
            desc.name, input.interface
        );
        let mut first = Faults::default();
        first.add(syn::Error::new_spanned(input.trait_ident, message));
        first.extend(faults);
        faults = first;
    }
    faults.finish()?;

    let mut items = bytes;
    items.extend(walk.items);
    Ok(wrap(items))
}

/// The checks, in one anonymous `const` block.
fn wrap(items: Vec<TokenStream2>) -> TokenStream2 {
    if items.is_empty() {
        return quote! {};
    }
    quote! {
        // The aliases and the edge checks exist only to be type-checked. A
        // check of a struct of thousands of fields runs long, and ends.
        #[allow(dead_code, long_running_const_eval)]
        const _: () = {
            #(#items)*
        };
    }
}

/// What an author is told to write instead of a `Vec<u8>` the codec does not
/// carry as bytes.
const SIGNATURE_ADVICE: &str = "write `caravan_rpc::Bytes` there; a `Vec<u8>` is bytes on the wire only as a parameter's or a result's type itself, or inside `Option`, `Vec`, `HashMap` and `BTreeMap` written in the signature";

/// For each parameter and result, the check that the type the codec carries
/// holds no `Vec<u8>` Serde would write as a list of integers: one behind a
/// `Box` or a type alias, which the codec cannot see as bytes.
fn serde_bytes(methods: &[MethodSpec]) -> Vec<TokenStream2> {
    let mut items = Vec::new();
    for m in methods {
        for p in &m.params {
            let place = format!("parameter `{}` of `{}`", p.rust_name, m.rust_name);
            items.push(crate::shape::raise_bytes(
                p.orig_ty.span(),
                &p.wire_ty(),
                &place,
                SIGNATURE_ADVICE,
            ));
        }
        if matches!(&m.ok_ty, Type::Tuple(t) if t.elems.is_empty()) {
            continue;
        }
        let place = format!("the result of `{}`", m.rust_name);
        items.push(crate::shape::raise_bytes(
            m.ok_ty.span(),
            &m.ok_wire_ty(),
            &place,
            SIGNATURE_ADVICE,
        ));
    }
    items
}

/// Build errors, reported together.
#[derive(Default)]
struct Faults(Option<syn::Error>);

impl Faults {
    fn add(&mut self, e: syn::Error) {
        match &mut self.0 {
            Some(all) => all.combine(e),
            None => self.0 = Some(e),
        }
    }

    fn extend(&mut self, other: Faults) {
        if let Some(e) = other.0 {
            self.add(e);
        }
    }

    fn finish(&mut self) -> syn::Result<()> {
        match self.0.take() {
            Some(e) => Err(e),
            None => Ok(()),
        }
    }
}

// ---------------------------------------------------------------------------
// The depth limit
// ---------------------------------------------------------------------------

/// The list, map and nullable levels of a described type, counted with a
/// loop, and the `$defs` name its innermost type refers to, if any.
fn levels_to(ty: &model::Type) -> (usize, Option<&str>) {
    let mut levels = 0;
    let mut current = ty;
    loop {
        if current.nullable {
            levels += 1;
        }
        match &current.kind {
            Kind::List(inner) | Kind::Map(inner) => {
                levels += 1;
                current = inner;
            }
            Kind::Ref(name) => return (levels, Some(name)),
            _ => return (levels, None),
        }
    }
}

/// Where a counted path starts.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Start<'d> {
    Param { method: &'d str, param: &'d str },
    Result { method: &'d str },
    Details { error: &'d str },
}

impl fmt::Display for Start<'_> {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Start::Param { method, param } => write!(f, "method `{method}`, parameter `{param}`"),
            Start::Result { method } => write!(f, "method `{method}`, result"),
            Start::Details { error } => write!(f, "errors.{error}.details"),
        }
    }
}

/// A start whose deepest path is over [`MAX_DEPTH`], and the sentence that
/// says so.
#[derive(Debug)]
pub(crate) struct TooDeep<'d> {
    pub(crate) start: Start<'d>,
    pub(crate) message: String,
}

/// Every parameter, result and error's details of `desc` whose deepest path
/// nests more than [`MAX_DEPTH`] levels, in the description's order.
///
/// The count is exact wherever it is cheap. Structs that refer to one another
/// in a cycle form a recursive group; outside such groups each struct's
/// deepest path is found once and reused. Inside a group the deepest path
/// depends on which structs are already on it, so it is searched depth-first
/// from each struct the group is entered at, with the structs on the path
/// marked, and the search stops at the first path over the limit. Searches
/// share a budget of [`SEARCH_STEPS`] field steps; a group still to be
/// searched when it is spent is bounded instead, and a start is refused on
/// that bound only when no path actually found is over the limit, with a
/// message that says the count is a bound. The count never undercounts.
pub(crate) fn deep_paths(desc: &Description) -> Vec<TooDeep<'_>> {
    let mut starts: Vec<(Start<'_>, &model::Type)> = Vec::new();
    for m in &desc.methods {
        for p in &m.params {
            starts.push((
                Start::Param {
                    method: &m.name,
                    param: &p.name,
                },
                &p.schema,
            ));
        }
        if let Some(result) = &m.result {
            starts.push((Start::Result { method: &m.name }, result));
        }
    }
    for e in &desc.errors {
        if let Some(details) = &e.details {
            starts.push((Start::Details { error: &e.name }, details));
        }
    }
    let paths = Paths::new(desc, starts.iter().map(|(_, ty)| *ty));
    starts
        .into_iter()
        .filter_map(|(start, ty)| paths.judge(ty).map(|message| TooDeep { start, message }))
        .collect()
}

/// A field of a struct, for counting: its levels, and the struct its
/// innermost type is, if it is one.
struct Edge<'d> {
    name: &'d str,
    levels: usize,
    to: Option<usize>,
}

/// A struct of `$defs`, for counting.
struct Node<'d> {
    name: &'d str,
    edges: Vec<Edge<'d>>,
}

/// One step of a path: a struct, and the field taken out of it (`None` for a
/// struct with no fields, where the path ends).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Link {
    node: usize,
    edge: Option<usize>,
}

/// The paths from inside a struct, the struct itself not counted.
#[derive(Clone, Debug)]
struct Below {
    /// The largest count of a path actually found.
    found: usize,
    /// That path.
    links: Vec<Link>,
    /// No path counts more: equal to `found` when the count is exact.
    most: usize,
    /// When `most` is over `found`, the recursive group that was bounded.
    bounded: Option<usize>,
}

/// The structs of a description, grouped and counted.
struct Paths<'d> {
    nodes: Vec<Node<'d>>,
    index: HashMap<&'d str, usize>,
    /// Each struct's recursive group (a group of one for a struct in no cycle).
    group: Vec<usize>,
    /// Each group's structs. Groups are numbered so that a group's fields
    /// lead only to itself and to groups with smaller numbers.
    members: Vec<Vec<usize>>,
    /// The count from each struct a path enters its group at.
    below: Vec<Option<Below>>,
    on_path: Vec<bool>,
    steps: usize,
}

impl<'d> Paths<'d> {
    /// Count every path from `starts`.
    fn new(desc: &'d Description, starts: impl Iterator<Item = &'d model::Type>) -> Self {
        let structs: Vec<(&'d str, &'d [model::Field])> = desc
            .types
            .iter()
            .filter_map(|t| match &t.form {
                NamedForm::Struct(fields) => Some((t.name.as_str(), fields.as_slice())),
                NamedForm::Enum(_) => None,
            })
            .collect();
        let index: HashMap<&'d str, usize> = structs
            .iter()
            .enumerate()
            .map(|(i, (name, _))| (*name, i))
            .collect();
        let nodes: Vec<Node<'d>> = structs
            .iter()
            .map(|(name, fields)| Node {
                name,
                edges: fields
                    .iter()
                    .map(|f| {
                        let (levels, end) = levels_to(&f.ty);
                        Edge {
                            name: &f.name,
                            levels,
                            to: end.and_then(|n| index.get(n).copied()),
                        }
                    })
                    .collect(),
            })
            .collect();
        let (group, members) = groups(&nodes);
        let n = nodes.len();
        let mut paths = Paths {
            nodes,
            index,
            group,
            members,
            below: vec![None; n],
            on_path: vec![false; n],
            steps: SEARCH_STEPS,
        };

        // The structs reached from a start, and among them those a path
        // enters a group at: a start's own struct, or one reached by a field
        // of another group.
        let mut reached = vec![false; n];
        let mut entered = vec![false; n];
        let mut queue: Vec<usize> = Vec::new();
        for ty in starts {
            if let Some(s) = levels_to(ty)
                .1
                .and_then(|name| paths.index.get(name).copied())
            {
                entered[s] = true;
                if !reached[s] {
                    reached[s] = true;
                    queue.push(s);
                }
            }
        }
        while let Some(x) = queue.pop() {
            for edge in &paths.nodes[x].edges {
                if let Some(t) = edge.to {
                    if paths.group[t] != paths.group[x] {
                        entered[t] = true;
                    }
                    if !reached[t] {
                        reached[t] = true;
                        queue.push(t);
                    }
                }
            }
        }
        // Groups in order, so every group a field leads out to is counted
        // before the group the field is in.
        for g in 0..paths.members.len() {
            for i in 0..paths.members[g].len() {
                let s = paths.members[g][i];
                if reached[s] && entered[s] {
                    let below = paths.search(s);
                    paths.below[s] = Some(below);
                }
            }
        }
        paths
    }

    /// The count from inside `s`, a struct its group is entered at: a
    /// depth-first search through the group, with the structs on the path
    /// marked so that a field back to one ends the path.
    fn search(&mut self, s: usize) -> Below {
        let g = self.group[s];
        let mut found = 0;
        let mut links: Vec<Link> = Vec::new();
        let mut most = 0;
        let mut bounded = None;
        let mut spent = false;
        if self.nodes[s].edges.is_empty() {
            links.push(Link {
                node: s,
                edge: None,
            });
        }
        // Each frame: a struct on the path, its next field, and the count on
        // entering it (from inside `s`).
        let mut frames: Vec<(usize, usize, usize)> = vec![(s, 0, 0)];
        self.on_path[s] = true;
        while let Some(top) = frames.last_mut() {
            let (x, e, at) = *top;
            let Some(edge) = self.nodes[x].edges.get(e) else {
                self.on_path[x] = false;
                frames.pop();
                continue;
            };
            top.1 += 1;
            if self.steps == 0 {
                spent = true;
                break;
            }
            self.steps -= 1;
            // What the rest of the path through this field counts: what a
            // path found counts, what no path counts more than, and the
            // struct of another group it continues in.
            let (real, upper, tail) = match edge.to {
                None => (edge.levels, edge.levels, None),
                Some(t) if self.group[t] != g => {
                    let b = self.below[t]
                        .as_ref()
                        .expect("a group's fields lead to groups counted before it");
                    (edge.levels + 1 + b.found, edge.levels + 1 + b.most, Some(t))
                }
                Some(t) if self.on_path[t] => (edge.levels + 1, edge.levels + 1, None),
                Some(t) => {
                    self.on_path[t] = true;
                    frames.push((t, 0, at + edge.levels + 1));
                    continue;
                }
            };
            if at + upper > most {
                most = at + upper;
                bounded = tail.and_then(|t| self.below[t].as_ref().and_then(|b| b.bounded));
            }
            if links.is_empty() || at + real > found {
                found = at + real;
                links = frames
                    .iter()
                    .map(|&(node, next, _)| Link {
                        node,
                        edge: Some(next - 1),
                    })
                    .collect();
                if let Some(t) = tail
                    && let Some(b) = &self.below[t]
                {
                    links.extend(b.links.iter().copied());
                }
                if found >= MAX_DEPTH {
                    // Every start that reaches `s` is over the limit already.
                    break;
                }
            }
        }
        for &(node, _, _) in &frames {
            self.on_path[node] = false;
        }
        if spent {
            let bound = self.bound(g);
            if bound > most {
                most = bound;
                bounded = Some(g);
            }
        }
        most = most.max(found);
        Below {
            found,
            links,
            most,
            bounded: if most > found { bounded } else { None },
        }
    }

    /// A count no path through group `g` exceeds, from whichever struct it is
    /// entered at, found without a search: a path visits each struct of the
    /// group at most once, so it counts at most the dearest field to the group
    /// out of every struct, plus the dearest way out of the group (a field
    /// that ends the path, refers back into the group, or leads to another
    /// group, counted with that group's own bound).
    fn bound(&self, g: usize) -> usize {
        let mut inside: usize = 0;
        let mut out: usize = 0;
        for &x in &self.members[g] {
            let mut step = 0;
            for edge in &self.nodes[x].edges {
                match edge.to {
                    Some(t) if self.group[t] == g => {
                        step = step.max(edge.levels + 1);
                        out = out.max(edge.levels + 1);
                    }
                    Some(t) => {
                        let beyond = self.below[t].as_ref().map_or(0, |b| b.most);
                        out = out.max(edge.levels.saturating_add(1).saturating_add(beyond));
                    }
                    None => out = out.max(edge.levels),
                }
            }
            inside = inside.saturating_add(step);
        }
        inside.saturating_add(out)
    }

    /// What the deepest path from `ty` counts, a path actually found and an
    /// upper bound, and the counted state of the struct it enters.
    fn count(&self, ty: &model::Type) -> (usize, usize, Option<&Below>) {
        let (levels, end) = levels_to(ty);
        match end.and_then(|name| self.index.get(name)) {
            Some(&s) => {
                let b = self.below[s]
                    .as_ref()
                    .expect("every struct a start enters is counted");
                (levels + 1 + b.found, levels + 1 + b.most, Some(b))
            }
            None => (levels, levels, None),
        }
    }

    /// The sentence that refuses `ty`, or `None` when every path from it is
    /// within the limit.
    fn judge(&self, ty: &model::Type) -> Option<String> {
        let (found, most, below) = self.count(ty);
        if found > MAX_DEPTH {
            let links = below.map_or(&[][..], |b| b.links.as_slice());
            let what = if links.is_empty() {
                String::from("the type")
            } else {
                format!("the path through {}", self.chain(links))
            };
            return Some(format!(
                "{what} nests {found} levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most {MAX_DEPTH} along one path; the description is valid, but deeper than this SDK supports"
            ));
        }
        if most > MAX_DEPTH {
            let g = below.and_then(|b| b.bounded).unwrap_or(0);
            return Some(format!(
                "the recursive types {} hold too many paths to count one by one, and by a bound on them, a path from here may nest {most} levels, counting each list, map and nullable level and each struct it enters, where Rust typed bindings support at most {MAX_DEPTH}; the description is valid, but this SDK cannot show that it is within its limit",
                self.group_names(g)
            ));
        }
        None
    }

    /// `$defs.Holder.field, then $defs.Inner.g`; a last field that refers
    /// back to a struct on the path says so.
    fn chain(&self, links: &[Link]) -> String {
        const SHOWN: usize = 16;
        let mut parts: Vec<String> = Vec::new();
        for (i, link) in links.iter().enumerate() {
            if i == SHOWN - 1 && links.len() > SHOWN {
                parts.push(format!("{} more fields", links.len() - i));
                break;
            }
            let node = &self.nodes[link.node];
            let mut part = match link.edge {
                Some(e) => format!("$defs.{}.{}", node.name, node.edges[e].name),
                None => format!("$defs.{}", node.name),
            };
            if i + 1 == links.len()
                && let Some(e) = link.edge
                && let Some(t) = node.edges[e].to
            {
                part.push_str(&format!(" (back to $defs.{})", self.nodes[t].name));
            }
            parts.push(part);
        }
        parts.join(", then ")
    }

    /// `$defs.A, $defs.B, $defs.C and 4 more`, sorted.
    fn group_names(&self, g: usize) -> String {
        let mut names: Vec<&str> = self.members[g]
            .iter()
            .map(|&x| self.nodes[x].name)
            .collect();
        names.sort_unstable();
        let shown: Vec<String> = names.iter().take(3).map(|n| format!("$defs.{n}")).collect();
        if names.len() > 3 {
            format!("{} and {} more", shown.join(", "), names.len() - 3)
        } else {
            shown.join(", ")
        }
    }
}

/// The recursive groups of `nodes` (strongly connected components, by
/// Tarjan's algorithm with an explicit stack), numbered so that a node's
/// fields lead only to its own group and to groups with smaller numbers.
fn groups(nodes: &[Node<'_>]) -> (Vec<usize>, Vec<Vec<usize>>) {
    const UNSEEN: usize = usize::MAX;
    let n = nodes.len();
    let mut order = vec![UNSEEN; n];
    let mut low = vec![0; n];
    let mut on_stack = vec![false; n];
    let mut stack: Vec<usize> = Vec::new();
    let mut group = vec![UNSEEN; n];
    let mut members: Vec<Vec<usize>> = Vec::new();
    let mut next = 0;
    for root in 0..n {
        if order[root] != UNSEEN {
            continue;
        }
        order[root] = next;
        low[root] = next;
        next += 1;
        stack.push(root);
        on_stack[root] = true;
        let mut calls: Vec<(usize, usize)> = vec![(root, 0)];
        while let Some(top) = calls.last_mut() {
            let v = top.0;
            if let Some(edge) = nodes[v].edges.get(top.1) {
                top.1 += 1;
                let Some(w) = edge.to else {
                    continue;
                };
                if order[w] == UNSEEN {
                    order[w] = next;
                    low[w] = next;
                    next += 1;
                    stack.push(w);
                    on_stack[w] = true;
                    calls.push((w, 0));
                } else if on_stack[w] {
                    low[v] = low[v].min(order[w]);
                }
                continue;
            }
            calls.pop();
            if let Some(&(parent, _)) = calls.last() {
                low[parent] = low[parent].min(low[v]);
            }
            if low[v] == order[v] {
                let id = members.len();
                let mut these = Vec::new();
                loop {
                    let w = stack.pop().expect("v is on the stack");
                    on_stack[w] = false;
                    group[w] = id;
                    these.push(w);
                    if w == v {
                        break;
                    }
                }
                members.push(these);
            }
        }
    }
    (group, members)
}

/// Refuse a described wagon with a path deeper than [`MAX_DEPTH`] (see
/// [`deep_paths`]), naming where it starts and the struct fields it goes
/// through, before anything walks the trait's types. Only the description is
/// counted: the checks emitted by [`emit`] prove that the trait's Rust types
/// are the types the description states, and a wagon with no description, or
/// an export build, is not counted.
pub(crate) fn refuse_deep(described: &Described, item: &ItemTrait) -> syn::Result<()> {
    let mut faults = Faults::default();
    if described.mode == Mode::Check
        && let Some(desc) = &described.description
    {
        depth_limits(&described.file(), desc, item, &described.lit, &mut faults);
    }
    faults.finish()
}

/// The trait's method with wire name `wire`, by its tokens.
fn trait_method<'i>(item: &'i ItemTrait, wire: &str) -> Option<&'i syn::TraitItemFn> {
    item.items.iter().find_map(|i| match i {
        TraitItem::Fn(m) => {
            let name = match args::wire_name(&m.attrs) {
                Ok(Some(lit)) => lit.value(),
                _ => unraw_ident_string(&m.sig.ident),
            };
            (name == wire).then_some(m)
        }
        _ => None,
    })
}

/// The type of `m`'s parameter with wire name `wire`, by its tokens.
fn trait_param<'i>(m: &'i syn::TraitItemFn, wire: &str) -> Option<&'i Type> {
    m.sig.inputs.iter().find_map(|input| match input {
        FnArg::Typed(pt) => {
            let name = match args::wire_name(&pt.attrs) {
                Ok(Some(lit)) => lit.value(),
                _ => match &*pt.pat {
                    syn::Pat::Ident(pi) => unraw_ident_string(&pi.ident),
                    _ => String::new(),
                },
            };
            (name == wire).then_some(&*pt.ty)
        }
        FnArg::Receiver(_) => None,
    })
}

/// Refuse every path deeper than [`MAX_DEPTH`] from a parameter, a result or
/// an error's details, naming where it starts and the struct fields it goes
/// through.
fn depth_limits(
    file: &str,
    desc: &Description,
    item: &ItemTrait,
    lit: &syn::LitStr,
    faults: &mut Faults,
) {
    for deep in deep_paths(desc) {
        // At the trait's own parameter or result type when there is one; an
        // error's details, and a method the trait lacks, at the attribute.
        let span = match deep.start {
            Start::Param { method, param } => {
                trait_method(item, method).and_then(|m| trait_param(m, param).map(|t| t.span()))
            }
            Start::Result { method } => {
                trait_method(item, method).and_then(|m| match &m.sig.output {
                    ReturnType::Type(_, ty) => Some(result_type(ty).span()),
                    ReturnType::Default => None,
                })
            }
            Start::Details { .. } => None,
        }
        .unwrap_or_else(|| lit.span());
        faults.add(syn::Error::new(
            span,
            format!("{file}: {}: {}", deep.start, deep.message),
        ));
    }
}

/// `T` in a return type written `Result<T, E>`, or the whole type.
fn result_type(ty: &Type) -> &Type {
    if let Type::Path(p) = ty
        && let Some(last) = p.path.segments.last()
        && let PathArguments::AngleBracketed(args) = &last.arguments
        && let Some(GenericArgument::Type(ok)) = args.args.first()
    {
        return ok;
    }
    ty
}

// ---------------------------------------------------------------------------
// The checks made on tokens
// ---------------------------------------------------------------------------

/// Pair each described method with the trait's method of the same wire name,
/// and check what tokens can show: parameter names and order, defaults,
/// whether a result is returned.
fn pair_methods<'a>(
    file: &str,
    desc: &'a Description,
    input: &'a Input<'_>,
    faults: &mut Faults,
) -> Vec<(&'a MethodSpec, &'a model::Method)> {
    let mut pairs = Vec::new();
    for method in &desc.methods {
        if !input.methods.iter().any(|m| m.wire_name == method.name) {
            faults.add(syn::Error::new_spanned(
                input.trait_ident,
                format!(
                    "{file}: methods.{} is described, but this trait has no method with that wire name",
                    method.name
                ),
            ));
        }
    }
    for spec in input.methods {
        let Some(method) = desc.methods.iter().find(|m| m.name == spec.wire_name) else {
            faults.add(syn::Error::new_spanned(
                &spec.ident,
                format!(
                    "{file}: method `{}` (wire name {:?}) is not described",
                    spec.rust_name, spec.wire_name
                ),
            ));
            continue;
        };
        let mut ok = true;
        if method.params.len() != spec.params.len() {
            ok = false;
            faults.add(syn::Error::new_spanned(
                &spec.ident,
                format!(
                    "{file}: methods.{} has {} parameters, but `{}` has {}",
                    method.name,
                    method.params.len(),
                    spec.rust_name,
                    spec.params.len()
                ),
            ));
        }
        for (i, (param, p)) in method.params.iter().zip(&spec.params).enumerate() {
            if param.name != p.wire_name {
                ok = false;
                faults.add(syn::Error::new_spanned(
                    &p.ident,
                    format!(
                        "{file}: methods.{}.params[{i}] is {:?}, but parameter {} of `{}` has the wire name {:?}",
                        method.name,
                        param.name,
                        i + 1,
                        spec.rust_name,
                        p.wire_name
                    ),
                ));
                continue;
            }
            let at = format!("methods.{}.params.{}", method.name, param.name);
            match (&param.default, &p.default) {
                (Some(json), Some(_)) => {
                    if let Err(e) = defaults::compare(file, &at, p, json, (desc, &param.schema)) {
                        faults.add(e);
                    }
                }
                (Some(_), None) => faults.add(syn::Error::new_spanned(
                    &p.ident,
                    format!(
                        "{file}: {at} has a default, but parameter `{}` has no #[default = ...]",
                        p.rust_name
                    ),
                )),
                (None, Some(_)) => faults.add(syn::Error::new_spanned(
                    &p.ident,
                    format!(
                        "{file}: {at} has no default, but parameter `{}` has #[default = ...]",
                        p.rust_name
                    ),
                )),
                (None, None) => {}
            }
        }
        let returns_unit = matches!(&spec.ok_ty, Type::Tuple(t) if t.elems.is_empty());
        match (&method.result, returns_unit) {
            (None, false) => {
                ok = false;
                faults.add(syn::Error::new_spanned(
                    &spec.ok_ty,
                    format!(
                        "{file}: methods.{} returns nothing, but `{}` returns a value",
                        method.name, spec.rust_name
                    ),
                ));
            }
            (Some(_), true) => {
                ok = false;
                faults.add(syn::Error::new_spanned(
                    &spec.ok_ty,
                    format!(
                        "{file}: methods.{} has a result, but `{}` returns ()",
                        method.name, spec.rust_name
                    ),
                ));
            }
            _ => {}
        }
        if ok {
            pairs.push((spec, method));
        }
    }
    pairs
}

// ---------------------------------------------------------------------------
// The checks emitted as items
// ---------------------------------------------------------------------------

struct Walk<'a> {
    file: &'a str,
    desc: &'a Description,
    items: Vec<TokenStream2>,
    next: usize,
    /// Each `$defs` entry reached so far, with the alias of the Rust type the
    /// first place that reached it found there.
    bound: HashMap<String, Ident>,
    /// Entries reached but not yet followed, with the span of the signature
    /// type through which they were first reached.
    queue: VecDeque<(String, Ident, Span)>,
    faults: Faults,
}

/// Where a value is, in the description and in Rust.
struct Place<'p> {
    span: Span,
    /// The place in the description, such as `$defs.Node.children`.
    at: String,
    /// The alias of the struct whose field holds the value, and the field's
    /// wire name; `None` for a parameter, a result or an error's details.
    parent: Option<(&'p Ident, &'p str)>,
    /// For a parameter, a result or an error's details: the Rust place.
    slot: String,
}

impl<'a> Walk<'a> {
    fn new(file: &'a str, desc: &'a Description) -> Self {
        Walk {
            file,
            desc,
            items: Vec::new(),
            next: 0,
            bound: HashMap::new(),
            queue: VecDeque::new(),
            faults: Faults::default(),
        }
    }

    fn sdk() -> TokenStream2 {
        quote! { ::caravan_rpc::__macro_support }
    }

    /// A new type alias for `ty`.
    fn alias(&mut self, span: Span, ty: TokenStream2) -> Ident {
        // Spanned at the signature type, like the alias itself: an error about
        // the type it names (say, that the wagon's module cannot see it)
        // points there rather than at the attribute.
        let id = format_ident!("__CaravanT{}", self.next, span = span);
        self.next += 1;
        self.items.push(respan(quote! { type #id = #ty; }, span));
        id
    }

    /// The checks of one method: its parameters, its result and its errors.
    fn method(&mut self, spec: &MethodSpec, method: &model::Method) {
        let sdk = Self::sdk();
        for (p, param) in spec.params.iter().zip(&method.params) {
            let span = p.orig_ty.span();
            // The type the codec carries, so that what the checks accept is
            // what goes on the wire: a `Vec<u8>` the codec carries as bytes
            // is `Bytes` here.
            let wire_ty = p.wire_ty();
            let start = self.alias(span, wire_ty);
            let at = format!("methods.{}.params.{}", method.name, param.name);
            let slot = format!("parameter `{}` of `{}`", p.rust_name, spec.rust_name);
            self.default_values(spec, p, span);
            self.walk(
                &start,
                &param.schema,
                Place {
                    span,
                    at,
                    parent: None,
                    slot,
                },
            );
        }
        if let Some(result) = &method.result {
            let span = spec.ok_ty.span();
            let ok_ty = spec.ok_wire_ty();
            let start = self.alias(span, ok_ty);
            self.walk(
                &start,
                result,
                Place {
                    span,
                    at: format!("methods.{}.result", method.name),
                    parent: None,
                    slot: format!("the result of `{}`", spec.rust_name),
                },
            );
        }

        // The error type: the declared errors the method lists, each with or
        // without details, and the details types followed like any other.
        let span = spec.err_ty.span();
        let err_ty = &spec.err_ty;
        let err = self.alias(span, quote! { #err_ty });
        let file = self.file;
        let method_name = &method.name;
        let mut expected = Vec::new();
        let mut with_details = Vec::new();
        for name in &method.errors {
            let details = self.desc.error(name).and_then(|e| e.details.clone());
            let has = details.is_some();
            expected.push(quote! { (#name, #has) });
            if let Some(details) = details {
                with_details.push((name.clone(), details));
            }
        }
        self.items.push(raise(
            span,
            quote_spanned! {span=> #sdk::check::errors::<#err>(#file, #method_name, &[#(#expected),*]) },
        ));
        let err_text = quote! { #err_ty }.to_string().replace(' ', "");
        for (name, details) in with_details {
            let start = self.alias(
                span,
                quote_spanned! {span=>
                    <#err as #sdk::shape::ErrorDetails<{ #sdk::check::error_index::<#err>(#name) }>>::Ty
                },
            );
            self.walk(
                &start,
                &details,
                Place {
                    span,
                    at: format!("errors.{name}.details"),
                    parent: None,
                    slot: format!("the details of `{err_text}` for {name}"),
                },
            );
        }
    }

    /// Follow every `$defs` entry reached, once each, until none is left.
    fn follow_named_types(&mut self) {
        let sdk = Self::sdk();
        while let Some((name, bound, span)) = self.queue.pop_front() {
            let file = self.file;
            let Some(def) = self.desc.named_type(&name) else {
                self.faults.add(syn::Error::new(
                    span,
                    format!("{file}: $defs has no entry {name:?}"),
                ));
                continue;
            };
            match &def.form {
                NamedForm::Enum(values) => {
                    self.items.push(raise(
                        span,
                        quote_spanned! {span=> #sdk::check::values::<#bound>(#file, #name, &[#(#values),*]) },
                    ));
                }
                NamedForm::Struct(fields) => {
                    let expected = fields.iter().map(|f| {
                        let (n, r) = (&f.name, f.required);
                        quote! { (#n, #r) }
                    });
                    self.items.push(raise(
                        span,
                        quote_spanned! {span=> #sdk::check::fields::<#bound>(#file, #name, &[#(#expected),*]) },
                    ));
                    for f in fields {
                        let field_name = &f.name;
                        // Spanned at the signature type the entry was reached
                        // from: a field type the wagon's module cannot see is
                        // reported there ("type `X` is private").
                        let start = self.alias(
                            span,
                            quote_spanned! {span=>
                                <#bound as #sdk::shape::Field<{ #sdk::check::field_index::<#bound>(#field_name) }>>::Ty
                            },
                        );
                        self.walk(
                            &start,
                            &f.ty,
                            Place {
                                span,
                                at: format!("$defs.{name}.{field_name}"),
                                parent: Some((&bound, field_name)),
                                slot: String::new(),
                            },
                        );
                    }
                }
            }
        }
    }

    /// Check the Rust type `start` against the described type `ty`, through
    /// its list and map levels, with a loop.
    fn walk(&mut self, start: &Ident, ty: &model::Type, place: Place<'_>) {
        let sdk = Self::sdk();
        let file = self.file;
        let span = place.span;
        let absent = quote! { #sdk::shape::Absent };
        let (parent, field) = match place.parent {
            Some((parent, field)) => (quote! { #parent }, field.to_string()),
            None => (absent, String::new()),
        };
        let slot = &place.slot;
        let mut current = start.clone();
        let mut dty = ty;
        let mut at = place.at.clone();
        let mut suffix = String::new();
        loop {
            let site = quote! {
                &#sdk::check::Site {
                    file: #file,
                    at: #at,
                    field: #field,
                    slot: #slot,
                    suffix: #suffix,
                }
            };
            let nullable = dty.nullable;
            let leaf = match &dty.kind {
                Kind::Boolean => Some(quote! { Boolean }),
                Kind::Integer => Some(quote! { Integer }),
                Kind::Number => Some(quote! { Number }),
                Kind::String => Some(quote! { String }),
                Kind::Bytes => Some(quote! { Bytes }),
                _ => None,
            };
            if let Some(kind) = leaf {
                self.items.push(raise(
                    span,
                    quote_spanned! {span=> #sdk::check::kind::<#current, #parent>(#site, #sdk::shape::Kind::#kind, #nullable) },
                ));
                return;
            }
            match &dty.kind {
                Kind::List(inner) | Kind::Map(inner) => {
                    let (kind, mark) = if matches!(dty.kind, Kind::List(_)) {
                        (quote! { List }, "[]")
                    } else {
                        (quote! { Map }, "{}")
                    };
                    self.items.push(raise(
                        span,
                        quote_spanned! {span=> #sdk::check::kind::<#current, #parent>(#site, #sdk::shape::Kind::#kind, #nullable) },
                    ));
                    current = self.alias(
                        span,
                        quote_spanned! {span=> <#current as #sdk::shape::WireType>::Elem },
                    );
                    dty = inner;
                    at.push_str(mark);
                    suffix.push_str(mark);
                }
                Kind::Ref(name) => {
                    if let Some(bound) = self.bound.get(name).cloned() {
                        self.items.push(raise(
                            span,
                            quote_spanned! {span=> #sdk::check::reference::<#current, #parent>(#site, #nullable) },
                        ));
                        self.edge(
                            span, &current, &bound, &parent, name, &at, &field, slot, &suffix,
                        );
                    } else {
                        self.items.push(raise(
                            span,
                            quote_spanned! {span=> #sdk::check::named::<#current, #parent>(#site, #name, #nullable) },
                        ));
                        let bound = self.alias(
                            span,
                            quote_spanned! {span=> <#current as #sdk::shape::WireType>::NonNull },
                        );
                        self.bound.insert(name.clone(), bound.clone());
                        self.queue.push_back((name.clone(), bound, span));
                    }
                    return;
                }
                _ => unreachable!("leaf kinds return above"),
            }
        }
    }

    /// The type-equality check of a place that reaches a `$defs` entry already
    /// bound: a trait implemented only for the bound type itself, whose
    /// message names the file, the place and the Rust field.
    #[allow(clippy::too_many_arguments)]
    fn edge(
        &mut self,
        span: Span,
        current: &Ident,
        bound: &Ident,
        parent: &TokenStream2,
        name: &str,
        at: &str,
        field: &str,
        slot: &str,
        suffix: &str,
    ) {
        let sdk = Self::sdk();
        let n = self.next;
        self.next += 1;
        let edge = format_ident!("__CaravanEdge{}", n);
        let check = format_ident!("__caravan_edge{}", n);
        let rust_place = if field.is_empty() {
            if suffix.is_empty() {
                slot.to_string()
            } else {
                format!("{slot} (at `{suffix}`)")
            }
        } else {
            format!("field `{field}{suffix}` of `{{P}}`")
        };
        // The message is a format string: `{Self}`, `{T}` and `{P}` are
        // filled in by the compiler, and every other brace is doubled.
        let message = format!(
            "{}: {} refers to $defs.{}, but {} is `{{Self}}`, not `{{T}}`, the Rust type $defs.{} is bound to",
            escape(self.file),
            escape(at),
            escape(name),
            if field.is_empty() {
                escape(&rust_place)
            } else {
                rust_place.replace("{}", "{{}}")
            },
            escape(name),
        );
        let label = format!(
            "this is not the Rust type $defs.{} is bound to",
            escape(name)
        );
        self.items.push(respan(
            quote! {
                #[diagnostic::on_unimplemented(message = #message, label = #label)]
                trait #edge<T: ?Sized, P: ?Sized> {}
                impl<T: ?Sized, P: ?Sized> #edge<T, P> for T {}
                fn #check() {
                    fn __caravan_same<A: ?Sized + #edge<B, P>, B: ?Sized, P: ?Sized>() {}
                    __caravan_same::<
                        <#current as #sdk::shape::WireType>::OrElse<#bound>,
                        #bound,
                        #parent,
                    >();
                }
            },
            span,
        ));
    }
}

impl Walk<'_> {
    /// The build-time checks of a parameter's default: [`default_checks`] on
    /// the default the Rust code states, each raised as a build error. The
    /// comparison with the file has already required the file's default to be
    /// the same value.
    fn default_values(&mut self, method: &MethodSpec, param: &ParamSpec, span: Span) {
        // A default the check cannot read is reported by the comparison.
        let Some(Ok(readings)) = defaults::param_read(param) else {
            return;
        };
        let prefix = format!("__CaravanD{}_", self.next);
        self.next += 1;
        let site = default_site(self.file, method, param);
        let (items, verdict) = reading_checks(&param.wire_ty(), &readings, span, &prefix, &site);
        if let Some(verdict) = verdict {
            self.items.push(raise(span, verdict));
        }
        self.items.extend(items);
    }
}

/// The checks of a default's readings ([`defaults::Readings`]): the type
/// aliases they name, and one verdict, `None` when there is nothing to
/// check. A default with two readings is checked as the reading the kind of
/// its type written `Bytes` selects, so a default is checked as what it is
/// read as.
pub(crate) fn reading_checks(
    wire_ty: &TokenStream2,
    readings: &defaults::Readings,
    span: Span,
    prefix: &str,
    site: &TokenStream2,
) -> (Vec<TokenStream2>, Option<TokenStream2>) {
    let (json, claims) = &readings.first;
    let first = default_checks(wire_ty, json, claims, span, prefix, site);
    let Some(((json, claims), _)) = &readings.as_list else {
        let verdict = first.first();
        return (first.items, verdict);
    };
    // The second reading's names: the first's prefix and `1_`, so that no
    // name of one is a name of the other (the first's end in digits alone),
    // and no letter follows an underscore, which rustc would warn of.
    let as_list = default_checks(wire_ty, json, claims, span, &format!("{prefix}1_"), site);
    let (a, b) = (first.first(), as_list.first());
    if a.is_none() && b.is_none() {
        return (Vec::new(), None);
    }
    let ok = quote! { ::core::result::Result::Ok(()) };
    let (a, b) = (a.unwrap_or_else(|| ok.clone()), b.unwrap_or(ok));
    let verdict = readings.choose(a, || b);
    let mut items = first.items;
    items.extend(as_list.items);
    (items, Some(verdict))
}

/// The checks of a parameter's default, the one rule an ordinary build and
/// an export apply to it: each number of the default is a value of the Rust
/// type that receives it (`WireType::NUMERIC`). A `u8` cannot hold `300`, an
/// `f32` cannot hold `0.1` exactly, and neither `f32` nor `f64` may default
/// to negative zero, which no description can state; a call that leaves the
/// argument out is given the default, so the default must be one.
///
/// The walk is driven by the default and by the Rust types alone, never by
/// a description file, so an export, which has no file, makes the same
/// checks as the ordinary build that reads one. It follows the JSON value
/// and, beside it, the Rust type along the associated types of
/// `caravan_rpc::__macro_support::shape`: a list's element type, and for an
/// object's member, the field of that name of a struct, or the value type of
/// a map (`member_index`). The type is the type the codec carries, an alias,
/// a path or a borrowed form resolved by the compiler, so a spelling of the
/// type cannot hide a number from the check. The walk uses a work list; each
/// Rust type reached is aliased once and checked once, against every number
/// found there.
pub(crate) struct DefaultChecks {
    /// The type aliases the checks name.
    pub(crate) items: Vec<TokenStream2>,
    /// Each check: an expression of type `caravan_rpc::__macro_support::check::Verdict`.
    pub(crate) verdicts: Vec<TokenStream2>,
}

impl DefaultChecks {
    /// One verdict: the first of the checks that refuses the default, the
    /// later ones not evaluated, so a default is told one reason at a time,
    /// in the order of [`default_checks`], and the advice of that reason
    /// stands on the checks before it. `None` when there are no checks.
    ///
    /// The checks are a flat sequence in a function of their own, each
    /// returning early when it refuses: what is emitted, and the depth of
    /// what rustc and the evaluation of the constant walk, does not grow with
    /// the number of checks.
    pub(crate) fn first(&self) -> Option<TokenStream2> {
        if self.verdicts.is_empty() {
            return None;
        }
        let verdicts = &self.verdicts;
        Some(quote! {
            {
                const fn __caravan_first() -> ::caravan_rpc::__macro_support::check::Verdict {
                    #(
                        if let ::core::result::Result::Err(__caravan_msg) = #verdicts {
                            return ::core::result::Result::Err(__caravan_msg);
                        }
                    )*
                    ::core::result::Result::Ok(())
                }
                __caravan_first()
            }
        })
    }
}

/// The type aliases a walk of a default names, each made once.
struct Aliases<'p> {
    prefix: &'p str,
    span: Span,
    items: Vec<TokenStream2>,
    /// Each associated type followed so far, by where it starts and the step
    /// taken, so that a long list follows its element type once.
    steps: HashMap<(Ident, String), Ident>,
}

impl Aliases<'_> {
    fn alias(&mut self, ty: TokenStream2) -> Ident {
        let id = format_ident!("{}{}", self.prefix, self.items.len(), span = self.span);
        // A step into a part of the default that holds no number names a
        // type no check uses.
        self.items.push(respan(
            quote! { #[allow(dead_code)] type #id = #ty; },
            self.span,
        ));
        id
    }

    fn step(&mut self, from: &Ident, how: &str, ty: TokenStream2) -> Ident {
        let key = (from.clone(), how.to_string());
        if let Some(found) = self.steps.get(&key) {
            return found.clone();
        }
        let id = self.alias(ty);
        self.steps.insert(key, id.clone());
        id
    }
}

/// The checks of `default`, a parameter's default as JSON, against `wire_ty`,
/// the type the codec carries for the parameter. Aliases are named with
/// `prefix`; `site` is an expression of type `&Site` that names the place.
/// See [`DefaultChecks`].
pub(crate) fn default_checks(
    wire_ty: &TokenStream2,
    default: &Json,
    claims: &[defaults::Claimed],
    span: Span,
    prefix: &str,
    site: &TokenStream2,
) -> DefaultChecks {
    let sdk = quote! { ::caravan_rpc::__macro_support };
    let mut aliases = Aliases {
        prefix,
        span,
        items: Vec::new(),
        steps: HashMap::new(),
    };
    let start = aliases.alias(wire_ty.clone());
    let mut integers: Vec<(Ident, Vec<TokenStream2>)> = Vec::new();
    let mut not_integers: Vec<(Ident, Vec<TokenStream2>)> = Vec::new();
    let mut beyond: Vec<(Ident, Vec<TokenStream2>)> = Vec::new();
    let mut numbers: Vec<(Ident, Vec<TokenStream2>)> = Vec::new();
    // Each check is made with whether it may advise (`advise`, an expression
    // of type `bool`): only when it is the one check of the default that
    // refuses it, so that what it advises is the whole correction. A check
    // that advises nothing ignores it.
    type Check = Box<dyn Fn(&TokenStream2) -> TokenStream2>;
    // The claims of the Rust forms come first: a form the type cannot be
    // written as is told so before what its value would be.
    let mut claimed: Vec<Check> = Vec::new();
    // The `Option`s a place's `Some`s claim come last: their advice wraps
    // the value as written, so it is given only once the value itself is one
    // of the type inside.
    let mut options: Vec<Check> = Vec::new();
    for c in claims {
        let mut current = start.clone();
        let mut path = Vec::new();
        for i in &c.at {
            current = aliases.step(
                &current,
                "[]",
                quote! { <#current as #sdk::shape::WireType>::Elem },
            );
            let seg = format!("[{i}]");
            path.push(quote! { (#seg, #seg, false) });
        }
        let at = quote! { &[#(#path),*] };
        let (sdk, site) = (sdk.clone(), site.clone());
        let (check, last): (Check, bool) = match c.claim.clone() {
            defaults::Claim::Suffix {
                written,
                suffix,
                bare,
            } => (
                Box::new(move |advise| {
                    quote_spanned! {span=>
                        #sdk::check::default_suffix::<#current>(#site, #written, #suffix, #bare, #at, #advise)
                    }
                }),
                false,
            ),
            defaults::Claim::Negated { written, unsigned } => (
                Box::new(move |advise| {
                    quote_spanned! {span=>
                        #sdk::check::default_negated::<#current>(#site, #written, #unsigned, #at, #advise)
                    }
                }),
                false,
            ),
            // The JSON form these advise replaces the whole attribute, the
            // `Some`s around the value too, so it is advised whatever the
            // checks of the `Option`s say; each advises it only for a
            // default that is the one value, at a type it is a value of.
            defaults::Claim::Text {
                written,
                text,
                json,
            } => (
                Box::new(move |_| {
                    quote_spanned! {span=>
                        #sdk::check::default_text::<#current>(#site, #written, #text, #json, #at, true)
                    }
                }),
                false,
            ),
            defaults::Claim::Map { written } => (
                Box::new(move |_| {
                    quote_spanned! {span=>
                        #sdk::check::default_map::<#current>(#site, #written, #at, true)
                    }
                }),
                false,
            ),
            defaults::Claim::Options {
                written,
                inner,
                kind,
                depth,
            } => {
                let kind = format_ident!("{kind}");
                (
                    Box::new(move |advise| {
                        quote_spanned! {span=>
                            #sdk::check::default_options::<#current>(#site, #written, #inner, #sdk::shape::Kind::#kind, #depth, #at, #advise)
                        }
                    }),
                    true,
                )
            }
            defaults::Claim::ByteString { written, json } => (
                Box::new(move |_| {
                    quote_spanned! {span=>
                        #sdk::check::default_byte_string::<#current>(#site, #written, #json, #at, true)
                    }
                }),
                false,
            ),
            defaults::Claim::NamedBytes { written, list } => (
                Box::new(move |_| {
                    quote_spanned! {span=>
                        #sdk::check::default_named_bytes::<#current>(#site, #written, #list, #at)
                    }
                }),
                false,
            ),
            defaults::Claim::NotBytes { told, advised } => (
                Box::new(move |advise| {
                    quote_spanned! {span=>
                        #sdk::check::default_not_bytes::<#current>(#site, #told, #advised, #at, #advise)
                    }
                }),
                false,
            ),
            defaults::Claim::None { written } => (
                Box::new(move |_| {
                    quote_spanned! {span=>
                        #sdk::check::default_none::<#current>(#site, #written, #at)
                    }
                }),
                true,
            ),
        };
        if last {
            options.push(check);
        } else {
            claimed.push(check);
        }
    }
    let mut work: Vec<(Ident, &Json, Vec<TokenStream2>)> = vec![(start, default, Vec::new())];
    while let Some((current, value, path)) = work.pop() {
        match value {
            Json::Number(n) => {
                let text = &n.text;
                let at = quote! { &[#(#path),*] };
                // The token decides, as on the wire (`wire/wire-v2.md`): an
                // integer token within ±(2^53 − 1) is checked against an
                // integer type's range; an integer token beyond it is no
                // value of an integer type; any other token (`1.0`, `1e2`) is
                // none either. A value with a fraction is no integer whatever
                // its spelling, and the description's own check says so.
                let Some(sorted) = sort_number(n) else {
                    continue;
                };
                let v = sorted.value;
                match sorted.integer {
                    Some(Ok(i)) => {
                        let lit = proc_macro2::Literal::i64_suffixed(i);
                        group(&mut integers, &current).push(quote! { (#text, #lit, #at) });
                    }
                    Some(Err(())) => group(&mut beyond, &current).push(quote! { (#text, #at) }),
                    None => group(&mut not_integers, &current).push(quote! { (#text, #at) }),
                }
                // The sign of a zero is kept: negative zero is refused.
                let magnitude = proc_macro2::Literal::f64_suffixed(v.abs());
                let lit = if v.is_sign_negative() {
                    quote! { -#magnitude }
                } else {
                    quote! { #magnitude }
                };
                group(&mut numbers, &current).push(quote! { (#text, #lit, #at) });
            }
            Json::Array(elements) => {
                let elem = aliases.step(
                    &current,
                    "[]",
                    quote! { <#current as #sdk::shape::WireType>::Elem },
                );
                for (i, element) in elements.iter().enumerate().rev() {
                    let seg = format!("[{i}]");
                    let mut path = path.clone();
                    path.push(quote! { (#seg, #seg, false) });
                    work.push((elem.clone(), element, path));
                }
            }
            Json::Object(members) => {
                let bound = aliases.step(
                    &current,
                    "!",
                    quote! { <#current as #sdk::shape::WireType>::NonNull },
                );
                for (key, member) in members.iter().rev() {
                    let ty = aliases.step(
                        &bound,
                        &format!(".{key}"),
                        quote! {
                            <#bound as #sdk::shape::Field<{ #sdk::check::member_index::<#bound>(#key) }>>::Ty
                        },
                    );
                    let as_member = format!("[{key:?}]");
                    let as_field = format!(".{key}");
                    let mut path = path.clone();
                    path.push(quote! {
                        (#as_member, #as_field, #sdk::shape::Kind::is(<#bound as #sdk::shape::WireType>::KIND, #sdk::shape::Kind::Map))
                    });
                    work.push((ty, member, path));
                }
            }
            // `null`, booleans and strings (bytes and enum values among them):
            // nothing here a Rust type the other checks accept cannot hold.
            _ => {}
        }
    }
    let mut checks = claimed;
    for (current, values) in beyond {
        let (sdk, site) = (sdk.clone(), site.clone());
        checks.push(Box::new(move |_| {
            quote_spanned! {span=>
                #sdk::check::default_beyond::<#current>(#site, &[#(#values),*])
            }
        }));
    }
    for (current, values) in integers {
        let (sdk, site) = (sdk.clone(), site.clone());
        checks.push(Box::new(move |_| {
            quote_spanned! {span=>
                #sdk::check::default_integers::<#current>(#site, &[#(#values),*])
            }
        }));
    }
    for (current, values) in not_integers {
        let (sdk, site) = (sdk.clone(), site.clone());
        checks.push(Box::new(move |_| {
            quote_spanned! {span=>
                #sdk::check::default_not_integers::<#current>(#site, &[#(#values),*])
            }
        }));
    }
    for (current, values) in numbers {
        let (sdk, site) = (sdk.clone(), site.clone());
        checks.push(Box::new(move |_| {
            quote_spanned! {span=>
                #sdk::check::default_numbers::<#current>(#site, &[#(#values),*])
            }
        }));
    }
    checks.extend(options);
    // How many checks refuse the default: counted once, in a constant of its
    // own, which each check that may advise names. The checks are one flat
    // list handed to one function, so the depth of what rustc walks does not
    // grow with their number.
    let mut items = aliases.items;
    let verdicts = if checks.is_empty() {
        Vec::new()
    } else {
        let refused = format_ident!("{}refused", prefix, span = span);
        let counted = checks.iter().map(|c| {
            let v = c(&quote! { false });
            quote! { ::core::result::Result::is_err(&#v) }
        });
        items.push(respan(
            quote! {
                #[allow(non_upper_case_globals)]
                const #refused: usize = #sdk::check::refusals(&[#(#counted),*]);
            },
            span,
        ));
        checks.iter().map(|c| c(&quote! { #refused == 1 })).collect()
    };
    DefaultChecks { items, verdicts }
}

/// The largest integer the wire carries, 2^53 − 1.
const MAX_SAFE_INTEGER: i64 = 9_007_199_254_740_991;

/// How the checks of a default take one number.
#[derive(Debug, PartialEq)]
pub(crate) struct Sorted {
    /// The double the number denotes, finite.
    pub(crate) value: f64,
    /// For an integer token: the integer, when it is within ±(2^53 − 1)
    /// (`-0` is the integer 0), or `Err` beyond it. `None` for any other
    /// token.
    pub(crate) integer: Option<Result<i64, ()>>,
}

/// How the checks take `n`: `None` when its double is not finite, which no
/// type holds (the readers refuse such a number before any type is known).
/// No step can overflow: the digits are compared, not converted, before the
/// integer is formed, however many there are.
pub(crate) fn sort_number(n: &model::Number) -> Option<Sorted> {
    let value = n.value();
    if !value.is_finite() {
        return None;
    }
    let integer = (n.token == model::Token::Integer).then(|| {
        let (negative, digits) = match n.text.strip_prefix('-') {
            Some(rest) => (true, rest),
            None => (false, n.text.as_str()),
        };
        let digits = digits.trim_start_matches('0');
        // 2^53 − 1 has 16 digits.
        if digits.len() > 16 || !digits.bytes().all(|b| b.is_ascii_digit()) {
            return Err(());
        }
        let magnitude: i64 = if digits.is_empty() { 0 } else { digits.parse().map_err(|_| ())? };
        if magnitude > MAX_SAFE_INTEGER {
            return Err(());
        }
        Ok(if negative { -magnitude } else { magnitude })
    });
    Some(Sorted { value, integer })
}

/// The `&Site` of `param`'s default in `method`, as an expression: the file
/// as the attribute writes it, `methods.<method>.params.<param>` with their
/// wire names, and the Rust place.
pub(crate) fn default_site(file: &str, method: &MethodSpec, param: &ParamSpec) -> TokenStream2 {
    let sdk = quote! { ::caravan_rpc::__macro_support };
    let at = format!("methods.{}.params.{}", method.wire_name, param.wire_name);
    let slot = format!("parameter `{}` of `{}`", param.rust_name, method.rust_name);
    quote! {
        &#sdk::check::Site { file: #file, at: #at, field: "", slot: #slot, suffix: "" }
    }
}

/// The values found at `current`, in a list kept in the order first reached.
fn group<'g>(groups: &'g mut Vec<(Ident, Vec<TokenStream2>)>, current: &Ident) -> &'g mut Vec<TokenStream2> {
    let i = match groups.iter().position(|(id, _)| id == current) {
        Some(i) => i,
        None => {
            groups.push((current.clone(), Vec::new()));
            groups.len() - 1
        }
    };
    &mut groups[i].1
}

/// A `const` item that evaluates `verdict` and raises its message: the panic
/// is in the item itself, at `span`, so the build error points at the
/// signature and shows only the message.
fn raise(span: Span, verdict: TokenStream2) -> TokenStream2 {
    respan(
        quote! {
            const _: () = match #verdict {
                ::core::result::Result::Ok(()) => (),
                ::core::result::Result::Err(__caravan_msg) => ::core::panic!("{}", ::caravan_rpc::__macro_support::check::Msg::as_str(&__caravan_msg)),
            };
        },
        span,
    )
}

/// `tokens` with every token, inside groups too, at `span`. The checks are
/// emitted at the signature type they start from: an error rustc raises while
/// it checks them (a type the wagon's module cannot see, say) points there,
/// not at the attribute.
fn respan(tokens: TokenStream2, span: Span) -> TokenStream2 {
    use proc_macro2::{Group, TokenTree};
    let mut out = TokenStream2::new();
    let mut stack: Vec<(
        proc_macro2::token_stream::IntoIter,
        TokenStream2,
        Option<Group>,
    )> = vec![(tokens.into_iter(), TokenStream2::new(), None)];
    // An explicit stack rather than recursion: a deep type is many groups.
    while let Some((mut iter, mut acc, group)) = stack.pop() {
        match iter.next() {
            Some(TokenTree::Group(g)) => {
                let inner = g.stream().into_iter();
                stack.push((iter, acc, group));
                stack.push((inner, TokenStream2::new(), Some(g)));
            }
            Some(mut tt) => {
                tt.set_span(span);
                acc.extend([tt]);
                stack.push((iter, acc, group));
            }
            None => {
                let done = match group {
                    Some(g) => {
                        let mut ng = Group::new(g.delimiter(), acc);
                        ng.set_span(span);
                        TokenStream2::from(TokenTree::Group(ng))
                    }
                    None => acc,
                };
                match stack.last_mut() {
                    Some((_, parent, _)) => parent.extend(done),
                    None => out = done,
                }
            }
        }
    }
    out
}

/// `text` with its braces doubled, for a diagnostic format string.
fn escape(text: &str) -> String {
    text.replace('{', "{{").replace('}', "}}")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::description::model::{
        DeclaredError, Field, Method, NamedType, Param, Type, Version,
    };

    fn int() -> Type {
        Type {
            kind: Kind::Integer,
            nullable: false,
        }
    }

    fn maps(n: usize) -> Type {
        let mut t = int();
        for _ in 0..n {
            t = Type {
                kind: Kind::Map(Box::new(t)),
                nullable: false,
            };
        }
        t
    }

    fn lists(n: usize, inner: Type) -> Type {
        let mut t = inner;
        for _ in 0..n {
            t = Type {
                kind: Kind::List(Box::new(t)),
                nullable: false,
            };
        }
        t
    }

    fn named(name: &str) -> Type {
        Type {
            kind: Kind::Ref(name.to_string()),
            nullable: false,
        }
    }

    fn nullable(mut t: Type) -> Type {
        t.nullable = true;
        t
    }

    fn structure(name: &str, fields: Vec<(&str, Type)>) -> NamedType {
        NamedType {
            name: name.to_string(),
            form: NamedForm::Struct(
                fields
                    .into_iter()
                    .map(|(f, ty)| Field {
                        name: f.to_string(),
                        ty,
                        required: true,
                    })
                    .collect(),
            ),
        }
    }

    fn enumeration(name: &str) -> NamedType {
        NamedType {
            name: name.to_string(),
            form: NamedForm::Enum(vec!["a".to_string(), "b".to_string()]),
        }
    }

    /// One method per parameter, `m0`, `m1`, …, each taking it as `value`.
    fn described(params: Vec<Type>, types: Vec<NamedType>) -> Description {
        Description {
            name: "Deep".to_string(),
            version: Version {
                major: 1,
                minor: 0,
                patch: 0,
            },
            methods: params
                .into_iter()
                .enumerate()
                .map(|(i, schema)| Method {
                    name: format!("m{i}"),
                    params: vec![Param {
                        name: "value".to_string(),
                        schema,
                        default: None,
                    }],
                    result: None,
                    errors: Vec::new(),
                })
                .collect(),
            errors: Vec::new(),
            types,
        }
    }

    /// Each parameter's count: a path found, and the bound.
    fn counts(desc: &Description) -> Vec<(usize, usize)> {
        let starts: Vec<&Type> = desc.methods.iter().map(|m| &m.params[0].schema).collect();
        let paths = Paths::new(desc, starts.iter().copied());
        starts
            .iter()
            .map(|ty| {
                let (found, most, _) = paths.count(ty);
                (found, most)
            })
            .collect()
    }

    fn refused(desc: &Description) -> Vec<String> {
        deep_paths(desc)
            .iter()
            .map(|d| format!("{}: {}", d.start, d.message))
            .collect()
    }

    /// A type of `testdata/interface/depth.txt`: `<levels>:<leaf>`.
    fn table_type(text: &str) -> Type {
        let (levels, leaf) = text.rsplit_once(':').expect("<levels>:<leaf>");
        let mut chars: Vec<char> = Vec::new();
        let mut rest = levels;
        while let Some(c) = rest.chars().next() {
            if c == '[' {
                let (group, after) = rest[1..].split_once("]*").expect("[...]*n");
                let digits: String = after.chars().take_while(char::is_ascii_digit).collect();
                let n: usize = digits.parse().expect("a count");
                for _ in 0..n {
                    chars.extend(group.chars());
                }
                rest = &after[digits.len()..];
            } else {
                chars.push(c);
                rest = &rest[1..];
            }
        }
        let mut ty = Type {
            kind: match leaf {
                "i" => Kind::Integer,
                "n" => Kind::Number,
                "s" => Kind::String,
                "b" => Kind::Bytes,
                name => Kind::Ref(name.strip_prefix('@').expect("a leaf").to_string()),
            },
            nullable: false,
        };
        for c in chars.into_iter().rev() {
            match c {
                'L' => ty = lists(1, ty),
                'M' => {
                    ty = Type {
                        kind: Kind::Map(Box::new(ty)),
                        nullable: false,
                    }
                }
                '?' => {
                    assert!(!ty.nullable, "{text}");
                    ty.nullable = true;
                }
                other => panic!("no level {other}"),
            }
        }
        ty
    }

    /// The shared table of the depth limit: every count and every message,
    /// as the export applies the same rule.
    #[test]
    fn the_depth_limit_is_the_shared_tables() {
        let table = include_str!("../../../../testdata/interface/depth.txt");
        let mut cases: Vec<(String, Vec<&str>)> = Vec::new();
        for line in table.lines() {
            if line.is_empty() || line.starts_with('#') {
                continue;
            }
            if let Some(name) = line.strip_prefix("case ") {
                cases.push((name.to_string(), Vec::new()));
            } else {
                cases.last_mut().expect("a case").1.push(line);
            }
        }
        assert!(cases.len() >= 25, "{}", cases.len());
        let mut starts_seen = 0;
        for (name, lines) in &cases {
            let mut desc = described(vec![], vec![]);
            let mut want: Vec<(usize, usize, Option<String>)> = Vec::new();
            for line in lines {
                let (word, rest) = line.split_once(' ').unwrap_or((line, ""));
                match word {
                    "type" => {
                        let mut parts = rest.split(' ');
                        let ty_name = parts.next().expect("a name");
                        let mut fields: Vec<(&str, Type)> = parts
                            .map(|f| {
                                let (n, t) = f.split_once('=').expect("<field>=<type>");
                                (n, table_type(t))
                            })
                            .collect();
                        fields.sort_by(|a, b| a.0.cmp(b.0));
                        desc.types.push(structure(ty_name, fields));
                    }
                    "enum" => desc.types.push(enumeration(rest)),
                    "chain" => {
                        let n: usize = rest.parse().unwrap();
                        for i in 1..=n {
                            let ty = if i == n {
                                int()
                            } else {
                                named(&format!("S{:02}", i + 1))
                            };
                            desc.types.push(structure(&format!("S{i:02}"), vec![("f", ty)]));
                        }
                    }
                    "complete" => {
                        let (n, levels) = rest.split_once(' ').unwrap();
                        let complete = complete(n.parse().unwrap(), levels.parse().unwrap());
                        desc.types.extend(complete.types);
                    }
                    "param" | "result" => {
                        let (ty, default) = match rest.split_once(" default ") {
                            Some((ty, json)) => (ty, Some(defaults::parse_json(json).unwrap())),
                            None => (rest, None),
                        };
                        let schema = table_type(ty);
                        let k = desc.methods.len();
                        desc.methods.push(Method {
                            name: format!("m{k}"),
                            params: if word == "param" {
                                vec![Param {
                                    name: "value".to_string(),
                                    schema: schema.clone(),
                                    default,
                                }]
                            } else {
                                Vec::new()
                            },
                            result: (word == "result").then_some(schema),
                            errors: Vec::new(),
                        });
                    }
                    "details" => {
                        let (error, ty) = rest.split_once(' ').unwrap();
                        desc.errors.push(DeclaredError {
                            name: error.to_string(),
                            details: Some(table_type(ty)),
                        });
                    }
                    "ok" | "refuse" => {
                        let mut parts = rest.splitn(3, ' ');
                        let found: usize = parts.next().unwrap().parse().unwrap();
                        let most: usize = parts.next().unwrap().parse().unwrap();
                        want.push((found, most, parts.next().map(str::to_string)));
                    }
                    other => panic!("{name}: no line {other}"),
                }
            }
            // The order of a description file.
            desc.types.sort_by(|a, b| a.name.cmp(&b.name));
            desc.errors.sort_by(|a, b| a.name.cmp(&b.name));
            assert!(desc.methods.len() <= 10, "{name}");
            let mut starts: Vec<&Type> = Vec::new();
            for m in &desc.methods {
                starts.extend(m.params.iter().map(|p| &p.schema));
                starts.extend(m.result.iter());
            }
            starts.extend(desc.errors.iter().filter_map(|e| e.details.as_ref()));
            assert_eq!(starts.len(), want.len(), "{name}");
            let paths = Paths::new(&desc, starts.iter().copied());
            let mut messages = deep_paths(&desc).into_iter().map(|d| format!("{}: {}", d.start, d.message));
            for (ty, (found, most, message)) in starts.iter().zip(&want) {
                let (f, m, _) = paths.count(ty);
                assert_eq!((f, m), (*found, *most), "{name}");
                if let Some(message) = message {
                    assert_eq!(messages.next().as_ref(), Some(message), "{name}");
                }
                starts_seen += 1;
            }
            assert_eq!(messages.next(), None, "{name}");
        }
        assert!(starts_seen > 80, "{starts_seen}");
    }

    fn exact(what: &str, n: usize) -> String {
        format!(
            "{what} nests {n} levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most 30 along one path; the description is valid, but deeper than this SDK supports"
        )
    }

    #[test]
    fn containers_alone_count_their_levels() {
        let desc = described(vec![maps(30), maps(31)], vec![]);
        assert_eq!(counts(&desc), vec![(30, 30), (31, 31)]);
        assert_eq!(
            refused(&desc),
            vec![format!(
                "method `m1`, parameter `value`: {}",
                exact("the type", 31)
            )]
        );
    }

    #[test]
    fn a_struct_entered_counts_one() {
        let desc = described(
            vec![named("Holder")],
            vec![structure("Holder", vec![("field", maps(29))])],
        );
        assert_eq!(counts(&desc), vec![(30, 30)]);
        assert!(refused(&desc).is_empty());

        let desc = described(
            vec![named("Holder")],
            vec![structure("Holder", vec![("field", maps(30))])],
        );
        assert_eq!(
            refused(&desc),
            vec![format!(
                "method `m0`, parameter `value`: {}",
                exact("the path through $defs.Holder.field", 31)
            )]
        );
    }

    #[test]
    fn containers_around_a_struct_count_with_its_fields() {
        // HashMap<String, Vec<Holder>> around a field of 27 maps.
        let around = |n| {
            described(
                vec![Type {
                    kind: Kind::Map(Box::new(lists(1, named("Holder")))),
                    nullable: false,
                }],
                vec![structure("Holder", vec![("field", maps(n))])],
            )
        };
        assert_eq!(counts(&around(27)), vec![(30, 30)]);
        assert!(refused(&around(27)).is_empty());
        assert_eq!(counts(&around(28)), vec![(31, 31)]);
        assert_eq!(refused(&around(28)).len(), 1);
    }

    #[test]
    fn a_cycle_reached_by_two_paths_is_counted_from_each() {
        // From X the path to X.deep is short; from Y it goes through Y.x
        // first. A count that remembered Y's deepest path as found while X
        // was on the path would miss the longer one.
        let types = |deep| {
            vec![
                structure("W", vec![("y", named("Y"))]),
                structure("X", vec![("deep", maps(deep)), ("y", named("Y"))]),
                structure("Y", vec![("shallow", int()), ("x", nullable(named("X")))]),
            ]
        };
        for order in [
            vec![named("X"), named("Y"), named("W")],
            vec![named("W"), named("Y"), named("X")],
            vec![named("Y"), named("X"), named("W")],
        ] {
            let desc = described(order.clone(), types(27));
            let got = counts(&desc);
            for (ty, (found, most)) in order.iter().zip(got) {
                assert_eq!(found, most);
                let want = match &ty.kind {
                    Kind::Ref(n) if n == "X" => 28,
                    Kind::Ref(n) if n == "Y" => 30,
                    _ => 31,
                };
                assert_eq!(found, want, "{ty:?}");
            }
            let w = order.iter().position(|t| *t == named("W")).expect("W");
            assert_eq!(
                refused(&desc),
                vec![format!(
                    "method `m{w}`, parameter `value`: {}",
                    exact(
                        "the path through $defs.W.y, then $defs.Y.x, then $defs.X.deep",
                        31
                    )
                )]
            );
        }
    }

    #[test]
    fn self_recursion_through_a_list_counts_the_way_back() {
        let types = vec![structure(
            "Node",
            vec![("children", lists(1, named("Node"))), ("label", int())],
        )];
        let desc = described(
            vec![
                named("Node"),
                lists(27, named("Node")),
                lists(28, named("Node")),
            ],
            types,
        );
        assert_eq!(counts(&desc), vec![(3, 3), (30, 30), (31, 31)]);
        assert_eq!(
            refused(&desc),
            vec![format!(
                "method `m2`, parameter `value`: {}",
                exact(
                    "the path through $defs.Node.children (back to $defs.Node)",
                    31
                )
            )]
        );
    }

    #[test]
    fn mutual_recursion() {
        let types = |deep| {
            vec![
                structure("A", vec![("b", lists(1, named("B")))]),
                structure("B", vec![("a", nullable(named("A"))), ("deep", maps(deep))]),
            ]
        };
        let desc = described(vec![named("A"), named("B")], types(27));
        assert_eq!(counts(&desc), vec![(30, 30), (28, 28)]);
        assert!(refused(&desc).is_empty());
        let desc = described(vec![named("A"), named("B")], types(28));
        assert_eq!(
            refused(&desc),
            vec![format!(
                "method `m0`, parameter `value`: {}",
                exact("the path through $defs.A.b, then $defs.B.deep", 31)
            )]
        );
    }

    #[test]
    fn a_diamond_takes_the_longer_side() {
        let types = |deep| {
            vec![
                structure("Bottom", vec![("deep", maps(deep))]),
                structure("L", vec![("b", lists(1, named("Bottom")))]),
                structure("R", vec![("b", named("Bottom"))]),
                structure("Top", vec![("l", named("L")), ("r", named("R"))]),
            ]
        };
        let desc = described(vec![named("Top"), named("R")], types(26));
        assert_eq!(counts(&desc), vec![(30, 30), (28, 28)]);
        let desc = described(vec![named("Top"), named("R")], types(27));
        assert_eq!(
            refused(&desc),
            vec![format!(
                "method `m0`, parameter `value`: {}",
                exact(
                    "the path through $defs.Top.l, then $defs.L.b, then $defs.Bottom.deep",
                    31
                )
            )]
        );
    }

    #[test]
    fn an_enum_ends_the_path_uncounted() {
        let desc = described(
            vec![named("Holder"), named("Kind"), named("Empty")],
            vec![
                structure("Empty", vec![]),
                structure("Holder", vec![("kind", lists(29, named("Kind")))]),
                enumeration("Kind"),
            ],
        );
        assert_eq!(counts(&desc), vec![(30, 30), (0, 0), (1, 1)]);
        assert!(refused(&desc).is_empty());
    }

    #[test]
    fn a_chain_of_structs_counts_each() {
        let chain = |n: usize| {
            let types = (1..=n)
                .map(|i| {
                    let ty = if i == n {
                        int()
                    } else {
                        named(&format!("S{:02}", i + 1))
                    };
                    structure(&format!("S{i:02}"), vec![("f", ty)])
                })
                .collect();
            described(vec![named("S01")], types)
        };
        assert_eq!(counts(&chain(30)), vec![(30, 30)]);
        assert!(refused(&chain(30)).is_empty());
        let refusal = refused(&chain(31));
        assert_eq!(refusal.len(), 1);
        assert!(
            refusal[0].contains("$defs.S15.f, then 16 more fields nests 31 levels"),
            "{refusal:?}"
        );
    }

    #[test]
    fn an_errors_details_are_a_start() {
        let with = |deep| {
            let mut desc = described(vec![], vec![structure("Det", vec![("f", maps(deep))])]);
            desc.errors = vec![DeclaredError {
                name: "Bad".to_string(),
                details: Some(named("Det")),
            }];
            desc
        };
        assert!(refused(&with(29)).is_empty());
        assert_eq!(
            refused(&with(30)),
            vec![format!(
                "errors.Bad.details: {}",
                exact("the path through $defs.Det.f", 31)
            )]
        );
    }

    /// A small deterministic generator, for the comparison below.
    struct Lcg(u64);

    impl Lcg {
        fn below(&mut self, n: u64) -> u64 {
            self.0 = self
                .0
                .wrapping_mul(6_364_136_223_846_793_005)
                .wrapping_add(1_442_695_040_888_963_407);
            (self.0 >> 33) % n
        }
    }

    /// The deepest path from inside struct `s` by the rule, every simple
    /// path tried (recursive, for small descriptions only).
    fn brute(desc: &Description, s: &str, on_path: &mut Vec<String>) -> usize {
        let Some(NamedForm::Struct(fields)) = desc.named_type(s).map(|t| &t.form) else {
            return 0;
        };
        on_path.push(s.to_string());
        let mut best = 0;
        for f in fields {
            let (levels, end) = levels_to(&f.ty);
            let here = match end {
                Some(t)
                    if matches!(
                        desc.named_type(t).map(|d| &d.form),
                        Some(NamedForm::Struct(_))
                    ) =>
                {
                    if on_path.iter().any(|p| p == t) {
                        levels + 1
                    } else {
                        levels + 1 + brute(desc, t, on_path)
                    }
                }
                _ => levels,
            };
            best = best.max(here);
        }
        on_path.pop();
        best
    }

    #[test]
    fn the_count_is_every_simple_paths_largest() {
        let mut rng = Lcg(7);
        for _ in 0..400 {
            let n = 1 + rng.below(7) as usize;
            let name = |i: usize| format!("T{i}");
            let mut types = Vec::new();
            for i in 0..n {
                let fields = (0..1 + rng.below(3))
                    .map(|k| {
                        let inner = match rng.below(4) {
                            0 => int(),
                            1 => named("E"),
                            _ => named(&name(rng.below(n as u64) as usize)),
                        };
                        // At most two levels a field: no path reaches
                        // the limit, where the search stops early.
                        let mut ty = lists(rng.below(2) as usize, inner);
                        if rng.below(3) == 0 {
                            ty = nullable(ty);
                        }
                        (["a", "b", "c"][k as usize], ty)
                    })
                    .collect();
                types.push(structure(&name(i), fields));
            }
            types.push(enumeration("E"));
            let desc = described((0..n).map(|i| named(&name(i))).collect(), types);
            for (i, (found, most)) in counts(&desc).into_iter().enumerate() {
                let want = 1 + brute(&desc, &name(i), &mut Vec::new());
                assert_eq!((found, most), (want, want), "T{i} of {:?}", desc.types);
            }
        }
    }

    /// `n` structs, each with a field to every struct, every field `levels`
    /// deep.
    fn complete(n: usize, levels: usize) -> Description {
        let name = |i: usize| format!("S{i:03}");
        let types = (0..n)
            .map(|i| {
                let fields: Vec<(String, Type)> = (0..n)
                    .map(|j| (format!("f{j:03}"), lists(levels, named(&name(j)))))
                    .collect();
                NamedType {
                    name: name(i),
                    form: NamedForm::Struct(
                        fields
                            .into_iter()
                            .map(|(f, ty)| Field {
                                name: f,
                                ty,
                                required: true,
                            })
                            .collect(),
                    ),
                }
            })
            .collect();
        described(vec![named(&name(0))], types)
    }

    #[test]
    fn too_many_paths_to_search_are_bounded() {
        // Twelve structs, each field one level: every path counts at most
        // 1 + 11 * 2 + 2 = 25, and there are billions of them. The bound
        // (12 * 2 + 2, plus the start) is within the limit, so it binds.
        let started = std::time::Instant::now();
        let desc = complete(12, 1);
        assert_eq!(counts(&desc), vec![(25, 27)]);
        assert!(refused(&desc).is_empty());

        // Fourteen: every path counts at most 29, but the bound is 31, so it
        // is refused, saying the count is a bound.
        let desc = complete(14, 1);
        assert_eq!(counts(&desc), vec![(29, 31)]);
        assert_eq!(
            refused(&desc),
            vec![
                "method `m0`, parameter `value`: the recursive types $defs.S000, $defs.S001, $defs.S002 and 11 more hold too many paths to count one by one, and by a bound on them, a path from here may nest 31 levels, counting each list, map and nullable level and each struct it enters, where Rust typed bindings support at most 30; the description is valid, but this SDK cannot show that it is within its limit".to_string()
            ]
        );
        assert!(started.elapsed().as_secs() < 30, "{:?}", started.elapsed());
    }

    #[test]
    fn hundreds_of_recursive_types_are_counted_quickly() {
        let started = std::time::Instant::now();
        // A long path exists and is found at once.
        let refusal = refused(&complete(300, 0));
        assert_eq!(refusal.len(), 1);
        assert!(
            refusal[0].contains("nests 30 levels") || refusal[0].contains("nests 31 levels"),
            "{refusal:?}"
        );
        // A ring of 300: one path, found at once.
        let ring = described(
            vec![named("S000")],
            (0..300)
                .map(|i| {
                    structure(
                        &format!("S{i:03}"),
                        vec![("next", named(&format!("S{:03}", (i + 1) % 300)))],
                    )
                })
                .collect(),
        );
        assert_eq!(refused(&ring).len(), 1);
        // A star of 300: S000 holds every other struct, and each holds S000
        // again; every path is short.
        let mut types = vec![structure(
            "S000",
            (1..300)
                .map(|j| (format!("f{j:03}"), named(&format!("S{j:03}"))))
                .collect::<Vec<_>>()
                .iter()
                .map(|(f, t)| (f.as_str(), t.clone()))
                .collect(),
        )];
        types.extend(
            (1..300)
                .map(|j| structure(&format!("S{j:03}"), vec![("back", nullable(named("S000")))])),
        );
        let star = described(vec![named("S000")], types);
        assert_eq!(counts(&star), vec![(4, 4)]);
        assert!(refused(&star).is_empty());
        assert!(started.elapsed().as_secs() < 30, "{:?}", started.elapsed());
    }

    // -----------------------------------------------------------------------
    // Numbers of a default: no token panics, and each is taken as the
    // reference below takes it.
    // -----------------------------------------------------------------------

    /// The reference: whether `t` is a JSON number token, by the grammar of
    /// RFC 8259 §6, written out here apart from the reader.
    fn json_grammar(t: &str) -> bool {
        let b = t.as_bytes();
        let mut i = 0;
        let digits = |i: &mut usize| {
            let start = *i;
            while *i < b.len() && b[*i].is_ascii_digit() {
                *i += 1;
            }
            *i > start
        };
        if i < b.len() && b[i] == b'-' {
            i += 1;
        }
        if i < b.len() && b[i] == b'0' {
            i += 1;
        } else if i < b.len() && (b'1'..=b'9').contains(&b[i]) {
            digits(&mut i);
        } else {
            return false;
        }
        if i < b.len() && b[i] == b'.' {
            i += 1;
            if !digits(&mut i) {
                return false;
            }
        }
        if i < b.len() && (b[i] == b'e' || b[i] == b'E') {
            i += 1;
            if i < b.len() && (b[i] == b'+' || b[i] == b'-') {
                i += 1;
            }
            if !digits(&mut i) {
                return false;
            }
        }
        i == b.len()
    }

    /// The reference: the integer an integer token denotes, when it is one
    /// within ±(2^53 − 1), by comparing its digits with those of 2^53 − 1.
    fn safe_integer(t: &str) -> Option<i64> {
        if t.contains(['.', 'e', 'E']) {
            return None;
        }
        let (negative, digits) = match t.strip_prefix('-') {
            Some(rest) => (true, rest),
            None => (false, t),
        };
        let digits = digits.trim_start_matches('0');
        const MAX: &str = "9007199254740991";
        if digits.len() > MAX.len() || (digits.len() == MAX.len() && digits > MAX) {
            return None;
        }
        let mut n: i64 = 0;
        for d in digits.bytes() {
            n = n * 10 + i64::from(d - b'0');
        }
        Some(if negative { -n } else { n })
    }

    /// The tokens: extremes around 2^63, 2^64, 2^127, 2^128, 10^38 and 10^39,
    /// 40 and 400 digits, with and without `-`, the same in exponent form,
    /// zeros leading and trailing in fraction and exponent; then random ones.
    fn number_tokens() -> Vec<String> {
        let mut base: Vec<String> = [
            "9223372036854775807",
            "9223372036854775808",
            "18446744073709551615",
            "18446744073709551616",
            "170141183460469231731687303715884105727",
            "170141183460469231731687303715884105728",
            "340282366920938463463374607431768211455",
            "340282366920938463463374607431768211456",
            "100000000000000000000000000000000000000",
            "1000000000000000000000000000000000000000",
            "9007199254740991",
            "9007199254740992",
            "9.223372036854775808e18",
            "1.8446744073709552e19",
            "1.7014118346046923e38",
            "1.7014118346046923e+38",
            "3.402823669209385e38",
            "3.4028236692093846e38",
            "1e38",
            "1e39",
            "1E39",
            "1e+039",
            "1e400",
            "1e-400",
            "1e308",
            "1.7976931348623157e308",
            "1.7976931348623159e308",
            "0",
            "00",
            "0.0",
            "0e0",
            "0.000",
            "1.000",
            "1.0e+0005",
            "1e-0005",
            "01",
            "1.",
            ".5",
            "1e",
            "1e+",
            "--1",
            "+1",
            "0x10",
        ]
        .iter()
        .map(|s| s.to_string())
        .collect();
        base.push("1".repeat(40));
        base.push(format!("1{}", "0".repeat(399)));
        base.push(format!("9{}", "9".repeat(399)));
        base.push(format!("0.{}1", "0".repeat(400)));
        base.push(format!("1.{}e5", "0".repeat(400)));
        let mut out = Vec::new();
        for t in &base {
            out.push(t.clone());
            if !t.starts_with('-') {
                out.push(format!("-{t}"));
            }
        }
        let mut rng = Lcg(0x5eed_0002);
        for _ in 0..4000 {
            let mut t = String::new();
            if rng.below(2) == 0 {
                t.push('-');
            }
            let longest = if rng.below(8) == 0 { 400 } else { 25 };
            let len = 1 + rng.below(longest);
            for _ in 0..len {
                t.push((b'0' + rng.below(10) as u8) as char);
            }
            if rng.below(3) == 0 {
                t.push('.');
                for _ in 0..rng.below(20) {
                    t.push((b'0' + rng.below(10) as u8) as char);
                }
            }
            if rng.below(3) == 0 {
                t.push(if rng.below(2) == 0 { 'e' } else { 'E' });
                match rng.below(3) {
                    0 => t.push('+'),
                    1 => t.push('-'),
                    _ => {}
                }
                for _ in 0..rng.below(5) {
                    t.push((b'0' + rng.below(10) as u8) as char);
                }
            }
            out.push(t);
        }
        out
    }

    /// Every token, alone and nested (in a list, in a map of lists), through
    /// the JSON reader and the typed sorting, and, as a Rust literal, through
    /// the Rust reader and the checks' code, under `catch_unwind`: none
    /// panics. A number position takes a token when it is JSON and its double
    /// is finite and not negative zero; an integer position when it is an
    /// integer token within ±(2^53 − 1), as the integer it denotes.
    #[test]
    fn no_number_token_panics_and_each_is_taken_as_the_reference_takes_it() {
        use std::panic::{AssertUnwindSafe, catch_unwind};
        let site = quote! { &SITE };
        let mut counted = (0, 0, 0);
        for t in number_tokens() {
            let finite = t.parse::<f64>().ok().filter(|v| v.is_finite());
            let json = json_grammar(&t) && finite.is_some();
            for (text, depth) in [(t.clone(), 0), (format!("[{t}]"), 1), (format!("{{\"k\": [{t}]}}"), 2)] {
                let read = catch_unwind(|| defaults::parse_json(&text))
                    .unwrap_or_else(|_| panic!("the JSON reader panicked on {text}"));
                assert_eq!(read.is_ok(), json, "{text}: {read:?}");
                let Ok(mut value) = read else {
                    continue;
                };
                counted.0 += 1;
                for _ in 0..depth {
                    value = match value {
                        Json::Array(mut items) => items.remove(0),
                        Json::Object(mut members) => members.remove(0).1,
                        other => other,
                    };
                }
                let Json::Number(n) = &value else {
                    panic!("{text}: {value:?}");
                };
                let sorted = catch_unwind(|| sort_number(n))
                    .unwrap_or_else(|_| panic!("the sorting panicked on {t}"))
                    .unwrap_or_else(|| panic!("{t}: a finite number was not sorted"));
                let double = finite.unwrap();
                assert_eq!(sorted.value.to_bits(), double.to_bits(), "{t}");
                // A number position.
                let number_ok = !(sorted.value == 0.0 && sorted.value.is_sign_negative());
                assert_eq!(number_ok, !(double == 0.0 && double.is_sign_negative()), "{t}");
                // An integer position, of `i64`, which holds all ±(2^53 − 1).
                let integer = match sorted.integer {
                    Some(Ok(i)) => Some(i),
                    _ => None,
                };
                assert_eq!(integer, safe_integer(&t), "{t}");
                for ty in [quote! { i64 }, quote! { f64 }, quote! { ::std::vec::Vec<f32> }] {
                    let wrapped = if depth == 1 { Json::Array(vec![value.clone()]) } else { value.clone() };
                    catch_unwind(AssertUnwindSafe(|| {
                        default_checks(&ty, &wrapped, &[], Span::call_site(), "__T", &site)
                    }))
                    .unwrap_or_else(|_| panic!("the checks panicked on {t}"));
                }
            }
            // As a Rust literal: digits, a fraction and an exponent are one.
            let unsigned = t.strip_prefix('-').unwrap_or(&t);
            let Ok(expr) = syn::parse_str::<syn::Expr>(&t) else {
                continue;
            };
            if unsigned.starts_with('-') || (!json_grammar(unsigned) && !unsigned.ends_with('.')) {
                continue;
            }
            counted.1 += 1;
            let read = catch_unwind(|| defaults::to_json(&expr, None).map_err(|r| r.message))
                .unwrap_or_else(|_| panic!("the Rust reader panicked on {t}"));
            match (read, finite) {
                (Ok(Json::Number(n)), Some(double)) => {
                    counted.2 += 1;
                    let float_literal = unsigned.contains(['.', 'e', 'E']);
                    assert_eq!(n.token == model::Token::Integer, !float_literal, "{t}");
                    let sorted = sort_number(&n).unwrap();
                    // A Rust integer literal `-0` is the integer 0.
                    if !(double == 0.0 && !float_literal) {
                        assert_eq!(sorted.value.to_bits(), double.to_bits(), "{t}");
                    }
                    let want = if float_literal { None } else { safe_integer(&t) };
                    assert_eq!(sorted.integer.and_then(Result::ok), want, "{t}");
                }
                (Err(message), None) => {
                    assert!(message.contains("beyond the range of a double"), "{t}: {message}");
                }
                (other, _) => panic!("{t}: {other:?}"),
            }
        }
        // Both readers were exercised, at every kind of token.
        assert!(counted.0 > 3000 && counted.1 > 1000 && counted.2 > 1000, "{counted:?}");
    }
}
