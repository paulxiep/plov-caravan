//! Step 2 of reading: the byte form (`wire/interface.md` §10, §12, §13).
//!
//! The accepted form of a JSON value: two-space indentation, one member or
//! element per line, members sorted by UTF-16 code units with the empty ones
//! and a void result left out, sorted lists sorted, the two pairs in order,
//! strings and numbers spelled as RFC 8785 spells them, and one LF at the
//! end. [`check`] walks the file beside that form and reports the first place
//! they differ, with the text the accepted form has there.
//!
//! The walk recurses once per level of nesting, which step 1 bounds at 256.

use super::json::{Id, Kind, Tree};
use super::role::Role;
use super::{Fault, fault, rule, text};

/// One level of indentation.
const INDENT: &str = "  ";

/// What every byte-form message ends with, after `; `.
pub(crate) const REWRITE: &str =
    "a description formatter rewrites the whole file into the accepted form";

/// Step 2: the first place the file departs from the accepted form.
pub(super) fn check(tree: &Tree<'_>) -> Result<(), Fault> {
    let walker = Walker { tree };
    walker.document()?;
    // The walk found no departure, so the file is its own accepted form.
    // Writing the value again and comparing guards the walk itself: a
    // difference here is a fault in this reader, reported rather than hidden.
    let mut out = String::with_capacity(tree.data.len());
    render(tree, tree.root, 0, &mut out);
    out.push('\n');
    let out = out.as_bytes();
    if out != tree.data {
        let mut i = 0;
        while i < out.len() && i < tree.data.len() && out[i] == tree.data[i] {
            i += 1;
        }
        // The expected text runs to the end of the accepted line.
        let mut end = i;
        while end < out.len() && out[end] != b'\n' {
            end += 1;
        }
        if end < out.len() && end == i {
            end += 1;
        }
        let expected = String::from_utf8_lossy(&out[i..end]).into_owned();
        return Err(fault(
            tree.data,
            i,
            rule::LAYOUT,
            expected.clone(),
            format!(
                "the file departs from the accepted form here; write {}; {REWRITE}",
                text::string(&expected)
            ),
        ));
    }
    Ok(())
}

fn indent(depth: usize) -> String {
    INDENT.repeat(depth)
}

/// The members of object `id` the accepted form writes, in its order.
fn canonical_members(tree: &Tree<'_>, id: Id, role: Role) -> Vec<usize> {
    let members = &tree.node(id).members;
    let mut kept: Vec<usize> = (0..members.len())
        .filter(|&i| {
            let m = &members[i];
            let key = tree.key(m);
            !role.omitted_when_empty(tree, key, m.value) && !role.void_result(tree, key, m.value)
        })
        .collect();
    kept.sort_by(|&a, &b| text::cmp_utf16(tree.key(&members[a]), tree.key(&members[b])));
    kept
}

/// The string each element of a sorted list is ordered by: a method's name,
/// or the entry itself. `None` for a list that is not sorted, or that holds
/// an entry with no such string, which is left as it is for the structure
/// check to refuse.
fn sort_keys<'t>(tree: &'t Tree<'_>, id: Id, role: Role) -> Option<Vec<&'t str>> {
    let items = &tree.node(id).items;
    if role == Role::Methods {
        items
            .iter()
            .map(|&e| {
                if tree.node(e).kind != Kind::Object {
                    return None;
                }
                let name = tree.get(e, "name")?;
                let name = tree.node(name);
                (name.kind == Kind::String).then_some(name.text.as_str())
            })
            .collect()
    } else if role.sorted_strings() {
        items
            .iter()
            .map(|&e| {
                let entry = tree.node(e);
                (entry.kind == Kind::String).then_some(entry.text.as_str())
            })
            .collect()
    } else {
        None
    }
}

/// The elements of array `id` in the order the accepted form writes them.
fn canonical_items(tree: &Tree<'_>, id: Id, role: Role) -> Vec<Id> {
    let mut items = tree.node(id).items.clone();
    if role.pair_swapped(tree, id) {
        items.swap(0, 1);
    }
    if let Some(keys) = sort_keys(tree, id, role) {
        let mut order: Vec<usize> = (0..items.len()).collect();
        order.sort_by(|&a, &b| text::cmp_utf16(keys[a], keys[b]));
        items = order.into_iter().map(|i| tree.node(id).items[i]).collect();
    }
    items
}

/// The accepted bytes of value `id` as the file holds it, without the final
/// LF. Used once the walk has found the file in the accepted form, so the
/// value's own order is the accepted order.
fn render(tree: &Tree<'_>, id: Id, depth: usize, out: &mut String) {
    let node = tree.node(id);
    match node.kind {
        Kind::Object if node.members.is_empty() => out.push_str("{}"),
        Kind::Object => {
            out.push_str("{\n");
            for (i, m) in node.members.iter().enumerate() {
                out.push_str(&indent(depth + 1));
                out.push_str(&text::string(tree.key(m)));
                out.push_str(": ");
                render(tree, m.value, depth + 1, out);
                if i + 1 < node.members.len() {
                    out.push(',');
                }
                out.push('\n');
            }
            out.push_str(&indent(depth));
            out.push('}');
        }
        Kind::Array if node.items.is_empty() => out.push_str("[]"),
        Kind::Array => {
            out.push_str("[\n");
            for (i, &e) in node.items.iter().enumerate() {
                out.push_str(&indent(depth + 1));
                render(tree, e, depth + 1, out);
                if i + 1 < node.items.len() {
                    out.push(',');
                }
                out.push('\n');
            }
            out.push_str(&indent(depth));
            out.push(']');
        }
        _ => out.push_str(&tree.first_token(id)),
    }
}

struct Walker<'t, 'a> {
    tree: &'t Tree<'a>,
}

impl Walker<'_, '_> {
    fn data(&self) -> &[u8] {
        self.tree.data
    }

    fn document(&self) -> Result<(), Fault> {
        let root = self.tree.root;
        let start = self.tree.node(root).start;
        // The file starts with its value: nothing, not even whitespace,
        // before it.
        if start != 0 {
            let want = self.tree.first_token(root);
            return Err(fault(
                self.data(),
                0,
                rule::LAYOUT,
                want.clone(),
                format!(
                    "the file starts with {}, but {} comes before it; remove that; {REWRITE}",
                    text::string(&want),
                    text::string(&String::from_utf8_lossy(&self.data()[..start])),
                ),
            ));
        }
        self.value(root, Role::Root, 0)?;
        self.end()
    }

    /// Compare the whitespace from offset `after` to the next token with
    /// `want`; `next` is that token as the accepted form writes it. Returns
    /// the token's offset.
    fn gap(&self, after: usize, want: &str, next: &str) -> Result<usize, Fault> {
        let data = self.data();
        let mut end = after;
        while end < data.len() && matches!(data[end], b' ' | b'\t' | b'\n' | b'\r') {
            end += 1;
        }
        self.space(after, end, want, next)?;
        Ok(end)
    }

    fn space(&self, start: usize, end: usize, want: &str, next: &str) -> Result<(), Fault> {
        let got = &self.data()[start..end];
        let want_bytes = want.as_bytes();
        if got == want_bytes {
            return Ok(());
        }
        let mut i = 0;
        while i < got.len() && i < want_bytes.len() && got[i] == want_bytes[i] {
            i += 1;
        }
        if got.get(i) == Some(&b'\r') {
            return Err(fault(
                self.data(),
                start + i,
                rule::LINE_ENDING,
                "\n",
                format!("lines end in LF only; remove the CR; {REWRITE}"),
            ));
        }
        if want.starts_with('\n')
            && got.first() == Some(&b'\n')
            && i >= 1
            && !got[1..].iter().any(|&b| b == b'\r' || b == b'\n')
        {
            return Err(fault(
                self.data(),
                start + 1,
                rule::INDENTATION,
                &want[1..],
                format!(
                    "indent each level by two spaces: this line takes {} spaces, and the file has {}; {REWRITE}",
                    want.len() - 1,
                    text::string(&String::from_utf8_lossy(&got[1..])),
                ),
            ));
        }
        let expected = format!("{}{next}", &want[i.min(want.len())..]);
        let found = String::from_utf8_lossy(&got[i.min(got.len())..]).into_owned();
        Err(fault(
            self.data(),
            start + i,
            rule::LAYOUT,
            expected.clone(),
            format!(
                "the whitespace here departs from the accepted layout: the file has {} before the next token where the accepted form has {}; write {}; {REWRITE}",
                text::string(&found),
                text::string(&want[i.min(want.len())..]),
                text::string(&expected),
            ),
        ))
    }

    /// What follows the top-level value: exactly one LF.
    fn end(&self) -> Result<(), Fault> {
        let data = self.data();
        let start = self.tree.node(self.tree.root).end;
        let got = &data[start..];
        if got == b"\n" {
            return Ok(());
        }
        if got.starts_with(b"\r") || got.starts_with(b"\n\r") {
            let at = got.iter().position(|&b| b == b'\r').unwrap_or(0);
            return Err(fault(
                data,
                start + at,
                rule::LINE_ENDING,
                "\n",
                format!("lines end in LF only; remove the CR; {REWRITE}"),
            ));
        }
        if got.is_empty() {
            return Err(fault(
                data,
                start,
                rule::FINAL_NEWLINE,
                "\n",
                format!("the file ends in exactly one LF after the final '}}'; add it; {REWRITE}"),
            ));
        }
        if got.starts_with(b"\n") {
            return Err(fault(
                data,
                start + 1,
                rule::FINAL_NEWLINE,
                "",
                format!(
                    "the file ends in exactly one LF after the final '}}', and {} follows it; remove that; {REWRITE}",
                    text::string(&String::from_utf8_lossy(&got[1..])),
                ),
            ));
        }
        self.space(start, data.len(), "\n", "")
    }

    fn value(&self, id: Id, role: Role, depth: usize) -> Result<(), Fault> {
        let node = self.tree.node(id);
        match node.kind {
            Kind::Object => self.object(id, role, depth),
            Kind::Array => self.array(id, role, depth),
            Kind::String => self.string(id),
            Kind::Number => {
                let want = text::number(node.number);
                let raw = self.tree.raw(id);
                if raw != want {
                    return Err(fault(
                        self.data(),
                        node.start,
                        rule::NUMBER_SPELLING,
                        want.clone(),
                        format!(
                            "the number {raw} is spelled {want} in the accepted form, as RFC 8785 (ECMAScript) spells it; write {want}; {REWRITE}"
                        ),
                    ));
                }
                Ok(())
            }
            _ => Ok(()),
        }
    }

    /// A string or a key, against its escaping in the accepted form.
    fn string(&self, id: Id) -> Result<(), Fault> {
        let node = self.tree.node(id);
        let want = text::string(&node.text);
        let raw = self.tree.raw(id);
        if raw != want {
            return Err(fault(
                self.data(),
                node.start,
                rule::STRING_ESCAPE,
                want.clone(),
                format!(
                    "the string {raw} is written {want} in the accepted form: escapes as RFC 8785 writes them, every other character as itself; write {want}; {REWRITE}"
                ),
            ));
        }
        Ok(())
    }

    fn object(&self, id: Id, role: Role, depth: usize) -> Result<(), Fault> {
        let tree = self.tree;
        let node = tree.node(id);
        if node.members.is_empty() {
            self.gap(node.start + 1, "", "}")?;
            return Ok(());
        }
        let order = canonical_members(tree, id, role);
        let inner = format!("\n{}", indent(depth + 1));
        let mut after = node.start + 1;
        for (i, m) in node.members.iter().enumerate() {
            let key = tree.key(m);
            let key_node = tree.node(m.key);
            let spelled = text::string(key);
            self.gap(after, &inner, &spelled)?;
            if role.omitted_when_empty(tree, key, m.value) {
                return Err(fault(
                    self.data(),
                    key_node.start,
                    rule::EMPTY_MEMBER,
                    format!("no {spelled}"),
                    format!("an empty {spelled} is left out; remove the member; {REWRITE}"),
                ));
            }
            if role.void_result(tree, key, m.value) {
                return Err(fault(
                    self.data(),
                    key_node.start,
                    rule::VOID_RESULT,
                    "no \"result\"",
                    format!(
                        "a method that returns nothing has no \"result\"; remove the member; {REWRITE}"
                    ),
                ));
            }
            // Every member before this one was kept (a dropped one is
            // reported above), so this one's place in the accepted order is
            // its place in the file.
            if order.get(i) != Some(&i) {
                let want = order
                    .get(i)
                    .map(|&o| text::string(tree.key(&node.members[o])))
                    .unwrap_or_default();
                return Err(fault(
                    self.data(),
                    key_node.start,
                    rule::KEY_ORDER,
                    want.clone(),
                    format!(
                        "keys are sorted by UTF-16 code units, so {want} belongs here, not {spelled}; {REWRITE}"
                    ),
                ));
            }
            self.string(m.key)?;
            self.gap(key_node.end, "", ":")?;
            self.gap(m.colon + 1, " ", &tree.first_token(m.value))?;
            self.value(m.value, role.member(key), depth + 1)?;
            if i + 1 < node.members.len() {
                let comma = self.gap(tree.node(m.value).end, "", ",")?;
                after = comma + 1;
            }
        }
        let last = node.members[node.members.len() - 1].value;
        self.gap(tree.node(last).end, &format!("\n{}", indent(depth)), "}")?;
        Ok(())
    }

    fn array(&self, id: Id, role: Role, depth: usize) -> Result<(), Fault> {
        let tree = self.tree;
        let node = tree.node(id);
        if node.items.is_empty() {
            self.gap(node.start + 1, "", "]")?;
            return Ok(());
        }
        let order = canonical_items(tree, id, role);
        let swapped = role.pair_swapped(tree, id);
        let keys = sort_keys(tree, id, role);
        let inner = format!("\n{}", indent(depth + 1));
        let element = role.element();
        let mut after = node.start + 1;
        for (i, &e) in node.items.iter().enumerate() {
            let entry = tree.node(e);
            self.gap(after, &inner, &tree.first_token(e))?;
            if i == 0 && swapped {
                let want = pair_first(tree, node.items[1]);
                return Err(fault(
                    self.data(),
                    entry.start,
                    rule::PAIR_ORDER,
                    want.clone(),
                    format!(
                        "a nullable type is written type first and null second, so {want} belongs first; swap the two entries; {REWRITE}"
                    ),
                ));
            }
            if keys.is_some() && order[i] != e {
                let want = text::string(&list_key(tree, order[i], role));
                return Err(fault(
                    self.data(),
                    entry.start,
                    rule::LIST_ORDER,
                    want.clone(),
                    format!(
                        "this list is sorted by UTF-16 code units, so {want} belongs here; {REWRITE}"
                    ),
                ));
            }
            self.value(e, element, depth + 1)?;
            if i + 1 < node.items.len() {
                let comma = self.gap(entry.end, "", ",")?;
                after = comma + 1;
            }
        }
        let last = node.items[node.items.len() - 1];
        self.gap(tree.node(last).end, &format!("\n{}", indent(depth)), "]")?;
        Ok(())
    }
}

/// The string a sorted list's entry is ordered by.
fn list_key(tree: &Tree<'_>, id: Id, role: Role) -> String {
    if role == Role::Methods {
        tree.get(id, "name")
            .map(|n| tree.node(n).text.clone())
            .unwrap_or_default()
    } else {
        tree.node(id).text.clone()
    }
}

/// The expected text of a pair written null first: the entry that belongs
/// first, as a JSON string (for a nullable reference, its `$ref`).
fn pair_first(tree: &Tree<'_>, other: Id) -> String {
    if tree.node(other).kind == Kind::Object
        && let Some(r) = tree.get(other, "$ref")
        && tree.node(r).kind == Kind::String
    {
        return text::string(&tree.node(r).text);
    }
    tree.first_token(other)
}
