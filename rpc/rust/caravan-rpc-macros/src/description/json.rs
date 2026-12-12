//! Step 1 of reading: the bytes as a JSON text (`wire/interface.md` §12,
//! §13).
//!
//! A small JSON parser that keeps what a general-purpose one erases: the byte
//! offset of every value, each string's and number's spelling as written,
//! every member of an object in file order (so a second key is seen), and
//! whether a string holds half of a surrogate pair. It keeps an explicit stack
//! of open arrays and objects instead of recursing, and refuses a container
//! that would open at depth 257 at its opening byte, so every later step
//! walks a value at most 256 deep.

use std::collections::HashSet;

use super::model::Json;
use super::role::Role;
use super::{Fault, fault, rule, text};

/// How deep arrays and objects nest, the top-level object being depth 1.
pub(super) const MAX_DEPTH: usize = 256;

/// The byte-order mark, which a description does not start with.
const BOM: &[u8] = b"\xEF\xBB\xBF";

/// The JSON type of a value.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Kind {
    Object,
    Array,
    String,
    Number,
    True,
    False,
    Null,
}

/// A value's index in its [`Tree`].
pub(super) type Id = usize;

/// One JSON value of the file and where it is.
#[derive(Debug)]
pub(super) struct Node {
    pub(super) kind: Kind,
    /// The offset of the value's first byte.
    pub(super) start: usize,
    /// The offset just after the value's last byte.
    pub(super) end: usize,
    /// An object's members, in file order.
    pub(super) members: Vec<Member>,
    /// An array's elements, in file order.
    pub(super) items: Vec<Id>,
    /// A string's decoded text. Half of a surrogate pair is decoded as
    /// U+FFFD and marked by `lone`.
    pub(super) text: String,
    /// Whether a string holds half of a surrogate pair.
    pub(super) lone: bool,
    /// The IEEE-754 double a number denotes.
    pub(super) number: f64,
}

/// One member of an object.
#[derive(Clone, Copy, Debug)]
pub(super) struct Member {
    /// The key, a string value.
    pub(super) key: Id,
    /// The offset of the colon.
    pub(super) colon: usize,
    pub(super) value: Id,
}

/// The parsed file: every value, and the file itself.
pub(super) struct Tree<'a> {
    /// The file's bytes, known to be UTF-8.
    pub(super) data: &'a [u8],
    source: &'a str,
    nodes: Vec<Node>,
    pub(super) root: Id,
}

impl<'a> Tree<'a> {
    pub(super) fn node(&self, id: Id) -> &Node {
        &self.nodes[id]
    }

    /// The value of the first member of object `id` called `key`.
    pub(super) fn get(&self, id: Id, key: &str) -> Option<Id> {
        self.member(id, key).map(|m| m.value)
    }

    /// The first member of object `id` called `key`.
    pub(super) fn member(&self, id: Id, key: &str) -> Option<Member> {
        self.nodes[id]
            .members
            .iter()
            .find(|m| self.nodes[m.key].text == key)
            .copied()
    }

    /// The key of member `m`.
    pub(super) fn key(&self, m: &Member) -> &str {
        &self.nodes[m.key].text
    }

    /// Whether `id` is a string, equal to `text`.
    pub(super) fn is_string(&self, id: Id, text: &str) -> bool {
        let node = &self.nodes[id];
        node.kind == Kind::String && node.text == text
    }

    /// A scalar's bytes as the file writes them.
    pub(super) fn raw(&self, id: Id) -> &'a str {
        let node = &self.nodes[id];
        &self.source[node.start..node.end]
    }

    /// The value's first token as the accepted form writes it.
    pub(super) fn first_token(&self, id: Id) -> String {
        let node = &self.nodes[id];
        match node.kind {
            Kind::Object => "{".to_string(),
            Kind::Array => "[".to_string(),
            Kind::String => text::string(&node.text),
            Kind::Number => text::number(node.number),
            Kind::True => "true".to_string(),
            Kind::False => "false".to_string(),
            Kind::Null => "null".to_string(),
        }
    }

    /// The value as a [`Json`], numbers spelled as the file spells them.
    /// The value nests at most [`MAX_DEPTH`] deep, which bounds the
    /// recursion.
    pub(super) fn to_json(&self, id: Id) -> Json {
        let node = &self.nodes[id];
        match node.kind {
            Kind::Object => Json::Object(
                node.members
                    .iter()
                    .map(|m| (self.key(m).to_string(), self.to_json(m.value)))
                    .collect(),
            ),
            Kind::Array => Json::Array(node.items.iter().map(|&e| self.to_json(e)).collect()),
            Kind::String => Json::String(node.text.clone()),
            Kind::Number => Json::Number(super::model::Number::json(self.raw(id))),
            Kind::True => Json::Bool(true),
            Kind::False => Json::Bool(false),
            Kind::Null => Json::Null,
        }
    }
}

/// Step 1: UTF-8, no byte-order mark, one JSON value, then, in file order, no
/// duplicate key, no lone surrogate and no two equal entries in a sorted list.
pub(super) fn read_text(data: &[u8]) -> Result<Tree<'_>, Fault> {
    let tree = parse(data)?;
    check_text(&tree, tree.root, Role::Root)?;
    Ok(tree)
}

/// UTF-8, no byte-order mark, one JSON value: the parse alone, with no check
/// of what the value holds.
pub(super) fn parse(data: &[u8]) -> Result<Tree<'_>, Fault> {
    let source = std::str::from_utf8(data).map_err(|e| {
        fault(
            data,
            e.valid_up_to(),
            rule::UTF8,
            "UTF-8",
            "the file is not valid UTF-8; save it as UTF-8",
        )
    })?;
    if data.starts_with(BOM) {
        return Err(fault(
            data,
            0,
            rule::BOM,
            "{",
            "the file starts with a byte-order mark; save it without one",
        ));
    }
    let mut parser = Parser {
        data,
        pos: 0,
        nodes: Vec::new(),
    };
    let root = parser.document()?;
    Ok(Tree {
        data,
        source,
        nodes: parser.nodes,
        root,
    })
}

struct Parser<'a> {
    data: &'a [u8],
    pos: usize,
    nodes: Vec<Node>,
}

/// An array or object that is open, with the key whose value comes next.
enum Open {
    Object { id: Id, key: Id, colon: usize },
    Array { id: Id },
}

impl Parser<'_> {
    fn fail(&self, at: usize, what: &str) -> Fault {
        fault(
            self.data,
            at,
            rule::JSON_SYNTAX,
            "JSON",
            format!("the file is not one JSON value: {what}; correct the JSON syntax"),
        )
    }

    fn peek(&self) -> Option<u8> {
        self.data.get(self.pos).copied()
    }

    fn skip_space(&mut self) {
        while let Some(b' ' | b'\t' | b'\n' | b'\r') = self.peek() {
            self.pos += 1;
        }
    }

    fn add(&mut self, kind: Kind, start: usize, end: usize) -> Id {
        self.nodes.push(Node {
            kind,
            start,
            end,
            members: Vec::new(),
            items: Vec::new(),
            text: String::new(),
            lone: false,
            number: 0.0,
        });
        self.nodes.len() - 1
    }

    /// One JSON value followed only by whitespace.
    fn document(&mut self) -> Result<Id, Fault> {
        let mut open: Vec<Open> = Vec::new();
        self.skip_space();
        let root = 'value: loop {
            // A value starts at `self.pos`.
            let mut done = match self.peek() {
                None => return Err(self.fail(self.pos, "the file ends where a value belongs")),
                Some(c @ (b'{' | b'[')) => {
                    if open.len() == MAX_DEPTH {
                        return Err(self.fail(
                            self.pos,
                            "arrays and objects nested deeper than 256, the top-level object being 1",
                        ));
                    }
                    let (kind, close) = if c == b'{' {
                        (Kind::Object, b'}')
                    } else {
                        (Kind::Array, b']')
                    };
                    let id = self.add(kind, self.pos, self.pos);
                    self.pos += 1;
                    self.skip_space();
                    if self.peek() == Some(close) {
                        self.pos += 1;
                        self.nodes[id].end = self.pos;
                        id
                    } else if kind == Kind::Object {
                        let (key, colon) = self.key()?;
                        open.push(Open::Object { id, key, colon });
                        continue 'value;
                    } else {
                        open.push(Open::Array { id });
                        continue 'value;
                    }
                }
                Some(b'"') => self.string()?,
                Some(b'-' | b'0'..=b'9') => self.number()?,
                Some(_) => self.literal()?,
            };
            // Put the value into the innermost open container, closing every
            // container that ends here.
            loop {
                let Some(top) = open.last() else {
                    break 'value done;
                };
                let (id, close, what) = match *top {
                    Open::Object { id, key, colon } => {
                        self.nodes[id].members.push(Member {
                            key,
                            colon,
                            value: done,
                        });
                        (id, b'}', "object")
                    }
                    Open::Array { id } => {
                        self.nodes[id].items.push(done);
                        (id, b']', "list")
                    }
                };
                self.skip_space();
                match self.peek() {
                    Some(b',') => {
                        self.pos += 1;
                        self.skip_space();
                        if let Some(Open::Object { key, colon, .. }) = open.last_mut() {
                            let (k, c) = self.key()?;
                            *key = k;
                            *colon = c;
                        }
                        continue 'value;
                    }
                    Some(c) if c == close => {
                        self.pos += 1;
                        self.nodes[id].end = self.pos;
                        open.pop();
                        done = id;
                    }
                    None => {
                        return Err(self.fail(self.pos, &format!("the file ends inside a {what}")));
                    }
                    Some(_) => {
                        return Err(self.fail(
                            self.pos,
                            &format!("a comma or '{}' expected", char::from(close)),
                        ));
                    }
                }
            }
        };
        self.skip_space();
        if self.pos != self.data.len() {
            return Err(self.fail(self.pos, "content after the JSON value"));
        }
        Ok(root)
    }

    /// A key, its colon and the whitespace after the colon.
    fn key(&mut self) -> Result<(Id, usize), Fault> {
        if self.peek() != Some(b'"') {
            return Err(self.fail(self.pos, "a key (a string) expected"));
        }
        let key = self.string()?;
        self.skip_space();
        if self.peek() != Some(b':') {
            return Err(self.fail(self.pos, "a colon expected after the key"));
        }
        let colon = self.pos;
        self.pos += 1;
        self.skip_space();
        Ok((key, colon))
    }

    fn literal(&mut self) -> Result<Id, Fault> {
        for (word, kind) in [
            (&b"true"[..], Kind::True),
            (&b"false"[..], Kind::False),
            (&b"null"[..], Kind::Null),
        ] {
            if self.data[self.pos..].starts_with(word) {
                let start = self.pos;
                self.pos += word.len();
                return Ok(self.add(kind, start, self.pos));
            }
        }
        Err(self.fail(self.pos, "an unexpected character where a value belongs"))
    }

    /// Four hexadecimal digits at `at`.
    fn hex4(&self, at: usize) -> Option<u32> {
        let digits = self.data.get(at..at + 4)?;
        let mut code = 0u32;
        for &b in digits {
            code = code << 4 | char::from(b).to_digit(16)?;
        }
        Some(code)
    }

    fn string(&mut self) -> Result<Id, Fault> {
        let start = self.pos;
        self.pos += 1;
        let mut out: Vec<u8> = Vec::new();
        let mut lone = false;
        loop {
            let Some(c) = self.peek() else {
                return Err(self.fail(self.pos, "the file ends inside a string"));
            };
            match c {
                b'"' => break,
                0x00..=0x1f => {
                    return Err(self.fail(self.pos, "a control character written raw in a string"));
                }
                b'\\' => {
                    let Some(e) = self.data.get(self.pos + 1).copied() else {
                        return Err(self.fail(self.pos, "the file ends inside an escape"));
                    };
                    let short = match e {
                        b'"' | b'\\' | b'/' => Some(e),
                        b'b' => Some(0x08),
                        b'f' => Some(0x0c),
                        b'n' => Some(b'\n'),
                        b'r' => Some(b'\r'),
                        b't' => Some(b'\t'),
                        b'u' => None,
                        _ => return Err(self.fail(self.pos, "an unknown escape")),
                    };
                    if let Some(byte) = short {
                        out.push(byte);
                        self.pos += 2;
                        continue;
                    }
                    let Some(unit) = self.hex4(self.pos + 2) else {
                        return Err(
                            self.fail(self.pos, "a \\u escape without four hexadecimal digits")
                        );
                    };
                    self.pos += 6;
                    let code = match unit {
                        0xD800..=0xDBFF => {
                            // A high surrogate: a low one must follow as an escape.
                            let low = if self.data[self.pos..].starts_with(b"\\u") {
                                self.hex4(self.pos + 2)
                            } else {
                                None
                            };
                            match low {
                                Some(low @ 0xDC00..=0xDFFF) => {
                                    self.pos += 6;
                                    0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00)
                                }
                                _ => {
                                    lone = true;
                                    0xFFFD
                                }
                            }
                        }
                        0xDC00..=0xDFFF => {
                            lone = true;
                            0xFFFD
                        }
                        _ => unit,
                    };
                    let ch = char::from_u32(code).unwrap_or('\u{FFFD}');
                    let mut buf = [0u8; 4];
                    out.extend_from_slice(ch.encode_utf8(&mut buf).as_bytes());
                }
                _ => {
                    out.push(c);
                    self.pos += 1;
                }
            }
        }
        self.pos += 1;
        // The file is UTF-8 and an escape writes whole characters, so the
        // text is UTF-8 too.
        let text = String::from_utf8(out)
            .unwrap_or_else(|e| String::from_utf8_lossy(e.as_bytes()).into_owned());
        let id = self.add(Kind::String, start, self.pos);
        self.nodes[id].text = text;
        self.nodes[id].lone = lone;
        Ok(id)
    }

    fn number(&mut self) -> Result<Id, Fault> {
        let d = self.data;
        let start = self.pos;
        let mut i = start;
        let digits = |mut i: usize| {
            while i < d.len() && d[i].is_ascii_digit() {
                i += 1;
            }
            i
        };
        if d.get(i) == Some(&b'-') {
            i += 1;
        }
        match d.get(i) {
            Some(b'0') => i += 1,
            Some(b'1'..=b'9') => i = digits(i),
            _ => return Err(self.fail(i, "a digit expected in a number")),
        }
        if d.get(i) == Some(&b'.') {
            i += 1;
            if !d.get(i).is_some_and(u8::is_ascii_digit) {
                return Err(self.fail(i, "a digit expected after the decimal point"));
            }
            i = digits(i);
        }
        if let Some(b'e' | b'E') = d.get(i) {
            i += 1;
            if let Some(b'+' | b'-') = d.get(i) {
                i += 1;
            }
            if !d.get(i).is_some_and(u8::is_ascii_digit) {
                return Err(self.fail(i, "a digit expected in the exponent"));
            }
            i = digits(i);
        }
        let raw = std::str::from_utf8(&d[start..i]).unwrap_or("");
        let value = match raw.parse::<f64>() {
            Ok(v) if v.is_finite() => v,
            _ => {
                return Err(self.fail(start, "a number outside the range of an IEEE-754 double"));
            }
        };
        self.pos = i;
        let id = self.add(Kind::Number, start, i);
        self.nodes[id].number = value;
        Ok(id)
    }
}

/// Duplicate keys, lone surrogates and equal entries of a sorted list, in file
/// order: the fault whose position comes first wins, and a lone surrogate in a
/// key comes before that key's duplicate. The value nests at most
/// [`MAX_DEPTH`] deep, which bounds the recursion.
fn check_text(tree: &Tree<'_>, id: Id, role: Role) -> Result<(), Fault> {
    let node = tree.node(id);
    match node.kind {
        Kind::String if node.lone => Err(lone(tree, id)),
        Kind::Object => {
            let mut seen: HashSet<&str> = HashSet::with_capacity(node.members.len());
            for m in &node.members {
                let key = tree.node(m.key);
                if key.lone {
                    return Err(lone(tree, m.key));
                }
                if !seen.insert(&key.text) {
                    let spelled = text::string(&key.text);
                    return Err(fault(
                        tree.data,
                        key.start,
                        rule::DUPLICATE_KEY,
                        format!("no second {spelled}"),
                        format!("the object has a second member {spelled}; keep one of them"),
                    ));
                }
                check_text(tree, m.value, role.member(&key.text))?;
            }
            Ok(())
        }
        Kind::Array => {
            let sorted = role.sorted_strings();
            let mut seen: HashSet<&str> = HashSet::new();
            for &e in &node.items {
                check_text(tree, e, role.element())?;
                let entry = tree.node(e);
                if sorted && entry.kind == Kind::String && !seen.insert(&entry.text) {
                    let spelled = text::string(&entry.text);
                    return Err(fault(
                        tree.data,
                        entry.start,
                        rule::DUPLICATE_ENTRY,
                        format!("no second {spelled}"),
                        format!("the sorted list holds {spelled} twice; keep one"),
                    ));
                }
            }
            Ok(())
        }
        _ => Ok(()),
    }
}

fn lone(tree: &Tree<'_>, id: Id) -> Fault {
    fault(
        tree.data,
        tree.node(id).start,
        rule::LONE_SURROGATE,
        "no lone surrogate",
        "the string holds half of a surrogate pair; write the whole character or remove the escape",
    )
}
