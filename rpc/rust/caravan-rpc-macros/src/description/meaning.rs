//! Step 4 of reading: what a description means (`wire/interface.md` §3, §4,
//! §7, §12, §13).
//!
//! References are resolved by name and never expanded, and each named type is
//! visited once. Every fault found is a candidate; the one earliest in the
//! file is reported (the first found, of two at one place). The walks over
//! named types keep explicit stacks and queues, since `$defs` may hold any
//! number of entries; a default is checked by recursion over its nesting,
//! which step 1 bounds at 256.

use std::collections::{HashMap, HashSet, VecDeque};

use super::json::{Id, Kind, Tree};
use super::structure::{
    Built, ErrorAt, Form, MAX_VERSION_COMPONENT, NamedAt, Ty, TyKind, json_type_name,
};
use super::{Fault, fault, rule, text};

/// The largest integer a default may hold, 2^53 − 1.
const MAX_SAFE_INTEGER: f64 = MAX_VERSION_COMPONENT as f64;

/// Step 4: the earliest fault of meaning, if any.
pub(super) fn check(tree: &Tree<'_>, built: &Built) -> Result<(), Fault> {
    let mut c = Checker {
        tree,
        built,
        types: built.types.iter().map(|t| (t.name.as_str(), t)).collect(),
        errors: built.errors.iter().map(|e| (e.name.as_str(), e)).collect(),
        found: Vec::new(),
    };
    c.names();
    c.references();
    c.fields();
    c.cycles();
    c.unused();
    c.defaults();
    let mut first: Option<(usize, Fault)> = None;
    for (at, f) in c.found {
        if first.as_ref().is_none_or(|(best, _)| at < *best) {
            first = Some((at, f));
        }
    }
    match first {
        Some((_, f)) => Err(f),
        None => Ok(()),
    }
}

struct Checker<'t, 'a> {
    tree: &'t Tree<'a>,
    built: &'t Built,
    types: HashMap<&'t str, &'t NamedAt>,
    errors: HashMap<&'t str, &'t ErrorAt>,
    found: Vec<(usize, Fault)>,
}

/// One scope of names: equal names, and equal camelCase forms.
struct Scope<'n> {
    what: &'static str,
    /// Whether two equal names are possible (they are not for the keys of
    /// one object).
    exact: bool,
    names: HashSet<&'n str>,
    camel: HashMap<String, &'n str>,
}

impl<'n> Scope<'n> {
    fn new(what: &'static str, exact: bool) -> Self {
        Scope {
            what,
            exact,
            names: HashSet::new(),
            camel: HashMap::new(),
        }
    }
}

impl<'t> Checker<'t, '_> {
    fn add(&mut self, at: usize, rule: &'static str, expected: String, message: String) {
        let f = fault(self.tree.data, at, rule, expected, message);
        self.found.push((at, f));
    }

    fn see<'n>(&mut self, scope: &mut Scope<'n>, name: &'n str, at: usize) {
        let spelled = text::string(name);
        if scope.exact && scope.names.contains(name) {
            self.add(
                at,
                rule::DUPLICATE_NAME,
                format!("no second {spelled}"),
                format!(
                    "{} {spelled} is declared twice; rename or remove one",
                    scope.what
                ),
            );
            return;
        }
        scope.names.insert(name);
        let form = text::camel_case(name);
        if let Some(other) = scope.camel.get(&form) {
            let form_spelled = text::string(&form);
            self.add(
                at,
                rule::CAMEL_COLLISION,
                format!("a name whose camelCase form is not {form_spelled}"),
                format!(
                    "{} {spelled} and {} have one camelCase form, {form_spelled}; rename one",
                    scope.what,
                    text::string(other)
                ),
            );
            return;
        }
        scope.camel.insert(form, name);
    }

    fn names(&mut self) {
        let built = self.built;
        let mut methods = Scope::new("the method", true);
        for m in &built.methods {
            self.see(&mut methods, &m.name, m.name_at);
            let mut params = Scope::new("the parameter", true);
            for p in &m.params {
                self.see(&mut params, &p.name, p.name_at);
            }
        }
        for t in &built.types {
            if let Form::Struct { fields, .. } = &t.form {
                let mut scope = Scope::new("the field", false);
                for f in fields {
                    self.see(&mut scope, &f.name, f.at);
                }
            }
        }
        for e in &built.errors {
            if self.types.contains_key(e.name.as_str()) {
                let spelled = text::string(&e.name);
                self.add(
                    e.at,
                    rule::DUPLICATE_NAME,
                    format!("no second {spelled}"),
                    format!("the error {spelled} has the name of a named type; rename one"),
                );
            }
        }
    }

    /// Every type the description writes, each with every type inside it:
    /// struct fields, declared errors' details, parameters and results.
    fn all_types(&self) -> Vec<&'t Ty> {
        let built = self.built;
        let mut out = Vec::new();
        for t in &built.types {
            if let Form::Struct { fields, .. } = &t.form {
                for f in fields {
                    out.extend(f.ty.chain());
                }
            }
        }
        for e in &built.errors {
            if let Some(d) = &e.details {
                out.extend(d.chain());
            }
        }
        for m in &built.methods {
            for p in &m.params {
                out.extend(p.schema.chain());
            }
            if let Some(r) = &m.result {
                out.extend(r.chain());
            }
        }
        out
    }

    fn references(&mut self) {
        for t in self.all_types() {
            if let TyKind::Ref(name) = &t.kind
                && !self.types.contains_key(name.as_str())
            {
                self.add(
                    t.ref_at,
                    rule::DANGLING_REFERENCE,
                    "a name in \"$defs\"".to_string(),
                    format!(
                        "the reference names {}, which \"$defs\" does not declare; declare it or correct the name",
                        text::string(name)
                    ),
                );
            }
        }
        let built = self.built;
        for m in &built.methods {
            for (e, at) in &m.errors {
                if !self.errors.contains_key(e.as_str()) {
                    self.add(
                        *at,
                        rule::DANGLING_ERROR,
                        "a name in \"errors\"".to_string(),
                        format!(
                            "the method {} lists {}, which \"errors\" does not declare; declare it or correct the name",
                            text::string(&m.name),
                            text::string(e)
                        ),
                    );
                }
            }
        }
    }

    fn fields(&mut self) {
        let built = self.built;
        for t in &built.types {
            let Form::Struct { fields, required } = &t.form else {
                continue;
            };
            for f in fields {
                if !f.required && !f.ty.nullable {
                    let spelled = text::string(&f.name);
                    self.add(
                        f.at,
                        rule::OMITTABLE_NOT_NULLABLE,
                        format!("a nullable type, or {spelled} in \"required\""),
                        format!(
                            "the field {spelled} may be left out, so its type must be nullable (absent means null); make the type nullable or list the field in \"required\""
                        ),
                    );
                }
            }
            for (name, at) in required {
                if !fields.iter().any(|f| &f.name == name) {
                    let spelled = text::string(name);
                    self.add(
                        *at,
                        rule::UNKNOWN_REQUIRED,
                        format!("no {spelled}"),
                        format!(
                            "\"required\" lists {spelled}, which \"properties\" does not have; remove it or add the field"
                        ),
                    );
                }
            }
        }
    }

    /// A cycle of required, non-null struct fields: such a struct has no
    /// finite value. Tarjan's algorithm over the named types, each visited
    /// once, with an explicit stack.
    fn cycles(&mut self) {
        struct Edge<'e> {
            to: usize,
            at: usize,
            field: &'e str,
        }
        let built = self.built;
        let index_of: HashMap<&str, usize> = built
            .types
            .iter()
            .enumerate()
            .map(|(i, t)| (t.name.as_str(), i))
            .collect();
        let edges: Vec<Vec<Edge<'_>>> = built
            .types
            .iter()
            .map(|t| match &t.form {
                Form::Struct { fields, .. } => fields
                    .iter()
                    .filter(|f| f.required && !f.ty.nullable)
                    .filter_map(|f| {
                        let TyKind::Ref(target) = &f.ty.kind else {
                            return None;
                        };
                        let &to = index_of.get(target.as_str())?;
                        matches!(built.types[to].form, Form::Struct { .. }).then_some(Edge {
                            to,
                            at: f.ty.ref_at,
                            field: &f.name,
                        })
                    })
                    .collect(),
                Form::Enum(_) => Vec::new(),
            })
            .collect();

        let n = built.types.len();
        let mut index: Vec<Option<usize>> = vec![None; n];
        let mut low = vec![0usize; n];
        let mut comp = vec![0usize; n];
        let mut on_stack = vec![false; n];
        let mut stack: Vec<usize> = Vec::new();
        let (mut next, mut comps) = (0usize, 0usize);
        for start in 0..n {
            if index[start].is_some() {
                continue;
            }
            // Each frame is a node and the next of its edges to follow.
            let mut frames: Vec<(usize, usize)> = vec![(start, 0)];
            index[start] = Some(next);
            low[start] = next;
            next += 1;
            stack.push(start);
            on_stack[start] = true;
            while let Some(frame) = frames.last_mut() {
                let v = frame.0;
                if let Some(edge) = edges[v].get(frame.1) {
                    frame.1 += 1;
                    let w = edge.to;
                    match index[w] {
                        None => {
                            index[w] = Some(next);
                            low[w] = next;
                            next += 1;
                            stack.push(w);
                            on_stack[w] = true;
                            frames.push((w, 0));
                        }
                        Some(iw) if on_stack[w] => low[v] = low[v].min(iw),
                        Some(_) => {}
                    }
                    continue;
                }
                frames.pop();
                if let Some(&(parent, _)) = frames.last() {
                    low[parent] = low[parent].min(low[v]);
                }
                if Some(low[v]) == index[v] {
                    while let Some(w) = stack.pop() {
                        on_stack[w] = false;
                        comp[w] = comps;
                        if w == v {
                            break;
                        }
                    }
                    comps += 1;
                }
            }
        }
        for (from, out) in edges.iter().enumerate() {
            for edge in out {
                if comp[from] == comp[edge.to] {
                    let (from_name, to_name) =
                        (&built.types[from].name, &built.types[edge.to].name);
                    self.add(
                        edge.at,
                        rule::REQUIRED_CYCLE,
                        "a list, a map or a nullable reference".to_string(),
                        format!(
                            "the required, non-null field {from_name}.{} refers to {to_name}, which leads back to {from_name} through required, non-null fields, so no finite value exists; make one field on the cycle a list, a map or a nullable reference",
                            edge.field
                        ),
                    );
                }
            }
        }
    }

    fn unused(&mut self) {
        let built = self.built;
        let mut reached: HashSet<&str> = HashSet::new();
        let mut queue: VecDeque<&NamedAt> = VecDeque::new();
        let visit =
            |t: &'t Ty, reached: &mut HashSet<&'t str>, queue: &mut VecDeque<&'t NamedAt>| {
                for inner in t.chain() {
                    if let TyKind::Ref(name) = &inner.kind
                        && let Some(&target) = self.types.get(name.as_str())
                        && reached.insert(name.as_str())
                    {
                        queue.push_back(target);
                    }
                }
            };
        for m in &built.methods {
            for p in &m.params {
                visit(&p.schema, &mut reached, &mut queue);
            }
            if let Some(r) = &m.result {
                visit(r, &mut reached, &mut queue);
            }
        }
        for e in &built.errors {
            if let Some(d) = &e.details {
                visit(d, &mut reached, &mut queue);
            }
        }
        while let Some(t) = queue.pop_front() {
            if let Form::Struct { fields, .. } = &t.form {
                for f in fields {
                    visit(&f.ty, &mut reached, &mut queue);
                }
            }
        }
        for t in &built.types {
            if !reached.contains(t.name.as_str()) {
                let spelled = text::string(&t.name);
                self.add(
                    t.at,
                    rule::UNUSED_TYPE,
                    format!("no {spelled}"),
                    format!(
                        "the named type {spelled} is reached from no method or declared error; remove it"
                    ),
                );
            }
        }
        let listed: HashSet<&str> = built
            .methods
            .iter()
            .flat_map(|m| m.errors.iter().map(|(e, _)| e.as_str()))
            .collect();
        for e in &built.errors {
            if !listed.contains(e.name.as_str()) {
                let spelled = text::string(&e.name);
                self.add(
                    e.at,
                    rule::UNUSED_ERROR,
                    format!("no {spelled}"),
                    format!("the error {spelled} is listed by no method; remove it or list it"),
                );
            }
        }
    }

    fn defaults(&mut self) {
        let built = self.built;
        for m in &built.methods {
            for p in &m.params {
                let Some(default) = p.default else {
                    continue;
                };
                if let Err((bad, why)) = self.valid(default, &p.schema) {
                    let want = format!("a value of type {}", p.schema.describe());
                    self.add(
                        self.tree.node(bad).start,
                        rule::DEFAULT_INVALID,
                        want.clone(),
                        format!(
                            "the default of {} is not a value of its type: {why}; write {want}",
                            text::string(&p.name)
                        ),
                    );
                }
            }
        }
    }

    /// Whether `v` is a value of `t`; if not, the first value that is not
    /// valid, with the reason.
    fn valid(&self, v: Id, t: &Ty) -> Result<(), (Id, String)> {
        let tree = self.tree;
        let node = tree.node(v);
        let wrong = |what: &str| {
            Err((
                v,
                format!("{} where {what} belongs", json_type_name(node.kind)),
            ))
        };
        if node.kind == Kind::Null {
            if t.nullable {
                return Ok(());
            }
            return Err((v, "null, for a type that is not nullable".to_string()));
        }
        match &t.kind {
            TyKind::Boolean => {
                if !matches!(node.kind, Kind::True | Kind::False) {
                    return wrong("a boolean");
                }
            }
            TyKind::Integer => {
                if node.kind != Kind::Number {
                    return wrong("an integer");
                }
                if node.number != node.number.trunc() {
                    return Err((v, "a number that is not an integer".to_string()));
                }
                if node.number.abs() > MAX_SAFE_INTEGER {
                    return Err((v, "an integer outside ±(2^53−1)".to_string()));
                }
            }
            TyKind::Number => {
                if node.kind != Kind::Number {
                    return wrong("a number");
                }
            }
            TyKind::String => {
                if node.kind != Kind::String {
                    return wrong("a string");
                }
            }
            TyKind::Bytes => {
                if node.kind != Kind::String {
                    return wrong("bytes (a base64 string)");
                }
                if !is_padded_base64(&node.text) {
                    return Err((v, "bytes that are not padded standard base64".to_string()));
                }
            }
            TyKind::List(elem) => {
                if node.kind != Kind::Array {
                    return wrong("a list");
                }
                for &e in &node.items {
                    self.valid(e, elem)?;
                }
            }
            TyKind::Map(elem) => {
                if node.kind != Kind::Object {
                    return wrong("a map");
                }
                for m in &node.members {
                    self.valid(m.value, elem)?;
                }
            }
            TyKind::Ref(name) => {
                // A dangling reference is reported as such.
                let Some(named) = self.types.get(name.as_str()) else {
                    return Ok(());
                };
                match &named.form {
                    Form::Enum(values) => {
                        if node.kind != Kind::String {
                            return wrong(&format!("a value of the enum {name}"));
                        }
                        if !values.contains(&node.text) {
                            return Err((
                                v,
                                format!(
                                    "{} is not a value of the enum {name}",
                                    text::string(&node.text)
                                ),
                            ));
                        }
                    }
                    Form::Struct { fields, .. } => {
                        if node.kind != Kind::Object {
                            return wrong(&format!("the struct {name}"));
                        }
                        for m in &node.members {
                            let key = tree.key(m);
                            let Some(field) = fields.iter().find(|f| f.name == key) else {
                                return Err((
                                    m.key,
                                    format!("the struct {name} has no field {}", text::string(key)),
                                ));
                            };
                            self.valid(m.value, &field.ty)?;
                        }
                        for f in fields {
                            if f.required && tree.get(v, &f.name).is_none() {
                                return Err((
                                    v,
                                    format!(
                                        "the struct {name} requires the field {}",
                                        text::string(&f.name)
                                    ),
                                ));
                            }
                        }
                    }
                }
            }
        }
        Ok(())
    }
}

/// Padded standard base64 in its one spelling: whole groups of four
/// characters of the standard alphabet, `=` only as the padding of the last
/// group, and the unused low bits of the last character before the padding
/// zero (`QQ==` is valid, `QR==` is not).
pub(super) fn is_padded_base64(s: &str) -> bool {
    fn value(c: u8) -> Option<u8> {
        match c {
            b'A'..=b'Z' => Some(c - b'A'),
            b'a'..=b'z' => Some(c - b'a' + 26),
            b'0'..=b'9' => Some(c - b'0' + 52),
            b'+' => Some(62),
            b'/' => Some(63),
            _ => None,
        }
    }
    let b = s.as_bytes();
    if !b.len().is_multiple_of(4) {
        return false;
    }
    let padding = b.iter().rev().take_while(|&&c| c == b'=').count();
    if padding > 2 {
        return false;
    }
    let body = &b[..b.len() - padding];
    let mut last = 0u8;
    for &c in body {
        match value(c) {
            Some(v) => last = v,
            None => return false,
        }
    }
    match padding {
        1 => last & 0b11 == 0,
        2 => last & 0b1111 == 0,
        _ => true,
    }
}

#[cfg(test)]
mod tests {
    use super::is_padded_base64;

    #[test]
    fn base64_is_padded_standard_with_zero_unused_bits() {
        for good in ["", "QQ==", "QUI=", "QUJD", "+/+/", "AAAAQQ=="] {
            assert!(is_padded_base64(good), "{good}");
        }
        for bad in [
            "QR==", "QUJ=", "QQ", "QQ=", "Q===", "QQ==QQ==", "QQ=A", "-_-_", "QU JD", "QUJD\n",
        ] {
            assert!(!is_padded_base64(bad), "{bad}");
        }
    }
}
