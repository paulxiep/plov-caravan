//! The depth limit of Rust typed bindings, applied by an export to the
//! description it is about to write.
//!
//! The ordinary build of a described wagon refuses a description with a path
//! deeper than [`MAX_DEPTH`] (`caravan-rpc-macros/src/check.rs`), so an export
//! that wrote one would replace a file the build accepts with one it refuses.
//! This is the same rule, on this crate's model, with the same messages: the
//! macro crate cannot share code with this one, so both are held to the table
//! `testdata/interface/depth.txt`, and the export test builds a real crate
//! with each.
//!
//! The model's sets are held in any order, so the structs, their fields and
//! the methods are taken here in the order a description file holds them
//! (sorted by name; a method's parameters in declared order), which is the
//! order the build counts them in.

use std::collections::HashMap;
use std::fmt;

use super::model::{Description, Field, NamedType, Type, TypeKind};

/// The most levels a path may nest in Rust typed bindings: the build's limit.
/// A path starts at a parameter, a result or an error's details and follows
/// the fields of every struct it reaches; each list, map and nullable level
/// along it counts one, and so does each struct it enters. A field that
/// refers back to a struct already on the path enters it once more and ends
/// the path there; an enum ends it and is not counted.
pub const MAX_DEPTH: usize = 30;

/// The most field steps the exact count takes over one description; past
/// this budget, a recursive group still to be counted is bounded instead.
const SEARCH_STEPS: usize = 1_000_000;

/// The list, map and nullable levels of a type, counted with a loop, and the
/// named type its innermost type refers to, if any.
fn levels_to(ty: &Type) -> (usize, Option<&str>) {
    let mut levels = 0;
    let mut current = ty;
    loop {
        if current.nullable {
            levels += 1;
        }
        match &current.kind {
            TypeKind::List(inner) | TypeKind::Map(inner) => {
                levels += 1;
                current = inner;
            }
            TypeKind::Ref(name) => return (levels, Some(name)),
            _ => return (levels, None),
        }
    }
}

/// Where a counted path starts.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Start<'d> {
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
/// says so: the build's own.
#[derive(Debug)]
pub struct TooDeep<'d> {
    pub start: Start<'d>,
    pub message: String,
}

/// Every parameter, result and error's details of `desc` whose deepest path
/// nests more than [`MAX_DEPTH`] levels, in the order of the description
/// file.
///
/// The count is exact wherever it is cheap. Structs that refer to one another
/// in a cycle form a recursive group; outside such groups each struct's
/// deepest path is found once and reused. Inside a group the deepest path is
/// searched depth-first from each struct the group is entered at, with the
/// structs on the path marked, and the search stops at the first path at the
/// limit. Searches share a budget of [`SEARCH_STEPS`] field steps; a group
/// still to be searched when it is spent is bounded instead, and a start is
/// refused on that bound only when no path actually found is over the limit,
/// with a message that says the count is a bound. The count never
/// undercounts.
pub fn deep_paths(desc: &Description) -> Vec<TooDeep<'_>> {
    let mut methods: Vec<_> = desc.methods.iter().collect();
    methods.sort_by(|a, b| a.name.cmp(&b.name));
    let mut starts: Vec<(Start<'_>, &Type)> = Vec::new();
    for m in methods {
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
    for (name, e) in &desc.errors {
        if let Some(details) = &e.details {
            starts.push((Start::Details { error: name }, details));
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

/// A struct of the description, for counting.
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
    fn new(desc: &'d Description, starts: impl Iterator<Item = &'d Type>) -> Self {
        // The named types by name, and each struct's fields by name: the
        // order of the file.
        let structs: Vec<(&'d str, Vec<&'d Field>)> = desc
            .types
            .iter()
            .filter_map(|(name, t)| match t {
                NamedType::Struct(fields) => {
                    let mut fields: Vec<&'d Field> = fields.iter().collect();
                    fields.sort_by(|a, b| a.name.cmp(&b.name));
                    Some((name.as_str(), fields))
                }
                NamedType::Enum(_) => None,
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
                        let (levels, end) = levels_to(&f.schema);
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
    fn count(&self, ty: &Type) -> (usize, usize, Option<&Below>) {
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
    fn judge(&self, ty: &Type) -> Option<String> {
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

#[cfg(test)]
mod tests;
