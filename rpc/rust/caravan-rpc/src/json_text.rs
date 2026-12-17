//! The rules every Wire 2 message follows as a JSON text (`wire/wire-v2.md`
//! §3, "JSON text"): each name once in its object, no unpaired surrogate, at
//! most [`MAX_DEPTH`] arrays and objects open at once.
//!
//! [`check`] reads a text to its end before anything binds it to a map, a
//! struct or a `serde_json::Value`, and [`write`] applies it to a message
//! about to be sent. The check keeps the open arrays and objects in a list of
//! its own and never calls itself, so the text cannot exhaust the call stack.
//! Only a text it has accepted may be read by [`deserializer`], which lifts
//! serde_json's own recursion limit.

use std::borrow::Cow;
use std::collections::HashSet;
use std::io;

use serde::Serialize;
use serde_json::de::StrRead;
use serde_json::ser::{CompactFormatter, Formatter};

use crate::codec::is_wire_identifier;

mod parts;
mod stack;
mod tokens;

#[cfg(feature = "server")]
pub(crate) use parts::take_apart;
pub(crate) use parts::{members, string, untyped};
pub(crate) use stack::{reading, start_writing, writing};
use stack::room_for_text;
use tokens::Tokens;

/// The most arrays and objects a message may have open at once, its envelope
/// included.
pub(crate) const MAX_DEPTH: usize = 256;

/// An object with at most this many names is searched; one with more gets a
/// set. It bounds the comparisons one name costs.
const SEARCHED_NAMES: usize = 8;

/// The most characters of one name, and steps at each end of one path, that a
/// message about a fault repeats.
const SHOWN_NAME: usize = 64;
const SHOWN_STEPS: usize = 4;

/// A JSON text that is valid and not nested too deep, and its first other
/// fault on each side of the line the wire draws: the envelope's own names,
/// and everything inside it.
pub(crate) struct Checked {
    /// A name of the outermost object given twice or holding an unpaired
    /// surrogate.
    pub(crate) envelope: Option<String>,
    /// The same anywhere else, or a string value with an unpaired surrogate, or
    /// a number beyond every double.
    pub(crate) inside: Option<String>,
    /// The most arrays and objects open at once.
    pub(crate) depth: usize,
    /// Whether the text holds the number token `-0` (not `-0.0`, not `-0e0`).
    pub(crate) minus_zero: bool,
}

impl Checked {
    /// The fault of a text that has no envelope to tell apart.
    pub(crate) fn fault(self) -> Option<String> {
        self.envelope.or(self.inside)
    }
}

/// Read `text` to its end. `Err` is a fault of syntax or depth, which comes
/// before any fault in [`Checked`] wherever the two sit.
pub(crate) fn check(text: &str) -> Result<Checked, String> {
    let mut reader = Reader {
        tokens: Tokens::new(text),
        open: Vec::new(),
        names: Vec::new(),
        checked: Checked {
            envelope: None,
            inside: None,
            depth: 0,
            minus_zero: false,
        },
    };
    reader.read()?;
    Ok(reader.checked)
}

/// A deserializer with no recursion limit, for a text [`check`] has accepted
/// or a part of one.
pub(crate) fn deserializer(text: &str) -> serde_json::Deserializer<StrRead<'_>> {
    let mut de = serde_json::Deserializer::from_str(text);
    de.disable_recursion_limit();
    de
}

/// The bytes of a complete message, refused when they break a rule.
pub(crate) fn write<T: Serialize>(message: &T) -> Result<Vec<u8>, String> {
    let mut bytes = Vec::new();
    let mut ser = serde_json::Serializer::with_formatter(&mut bytes, BoundedDepth::default());
    start_writing(|| message.serialize(&mut ser)).map_err(|e| e.to_string())?;
    let text = std::str::from_utf8(&bytes).map_err(|_| "the message is not UTF-8".to_string())?;
    match check(text)?.fault() {
        Some(fault) => Err(fault),
        None => Ok(bytes),
    }
}

pub(crate) fn too_deep() -> String {
    format!("more than {MAX_DEPTH} arrays and objects are open at once")
}

/// serde_json's compact form, which stops at the array or object that is one
/// too many: serializing calls itself once per level, so a value of any depth
/// must not be written whole before [`check`] sees it.
#[derive(Default)]
struct BoundedDepth {
    open: usize,
}

impl BoundedDepth {
    fn enter(&mut self) -> io::Result<()> {
        if self.open == MAX_DEPTH {
            return Err(io::Error::other(too_deep()));
        }
        room_for_text().map_err(io::Error::other)?;
        self.open += 1;
        Ok(())
    }
}

impl Formatter for BoundedDepth {
    fn begin_array<W: ?Sized + io::Write>(&mut self, writer: &mut W) -> io::Result<()> {
        self.enter()?;
        CompactFormatter.begin_array(writer)
    }

    fn end_array<W: ?Sized + io::Write>(&mut self, writer: &mut W) -> io::Result<()> {
        self.open -= 1;
        CompactFormatter.end_array(writer)
    }

    fn begin_object<W: ?Sized + io::Write>(&mut self, writer: &mut W) -> io::Result<()> {
        self.enter()?;
        CompactFormatter.begin_object(writer)
    }

    fn end_object<W: ?Sized + io::Write>(&mut self, writer: &mut W) -> io::Result<()> {
        self.open -= 1;
        CompactFormatter.end_object(writer)
    }
}

/// An array or object that is open.
enum Open<'t> {
    /// The index of the current element.
    Array(usize),
    Object {
        /// Where the object's names start in [`Reader::names`]. The last of
        /// them is the current member's.
        names_from: usize,
        /// Every name so far, once there are more than [`SEARCHED_NAMES`].
        set: Option<HashSet<Cow<'t, str>>>,
    },
}

struct Reader<'t> {
    tokens: Tokens<'t>,
    open: Vec<Open<'t>>,
    /// The names of every open object, decoded, outermost first.
    names: Vec<Cow<'t, str>>,
    checked: Checked,
}

impl<'t> Reader<'t> {
    fn read(&mut self) -> Result<(), String> {
        loop {
            self.value()?;
            // After a value: the ends of what it closes, then the next one.
            loop {
                let next = self.tokens.peek_past_space();
                match (self.open.last_mut(), next) {
                    (None, None) => return Ok(()),
                    (None, Some(_)) => return Err(self.tokens.expected("the end of the text")),
                    (Some(Open::Array(_)), Some(b']'))
                    | (Some(Open::Object { .. }), Some(b'}')) => self.close(),
                    (Some(Open::Array(index)), Some(b',')) => {
                        *index += 1;
                        self.tokens.at += 1;
                        break;
                    }
                    (Some(Open::Object { .. }), Some(b',')) => {
                        self.tokens.at += 1;
                        self.name()?;
                        break;
                    }
                    (Some(Open::Array(_)), _) => return Err(self.tokens.expected("`,` or `]`")),
                    (Some(Open::Object { .. }), _) => return Err(self.tokens.expected("`,` or `}`")),
                }
            }
        }
    }

    /// Read to the end of a scalar or of an empty array or object, opening
    /// every array and object on the way.
    fn value(&mut self) -> Result<(), String> {
        loop {
            match self.tokens.peek_past_space() {
                Some(b'[') => {
                    self.enter(Open::Array(0))?;
                    if self.tokens.peek_past_space() == Some(b']') {
                        self.close();
                        return Ok(());
                    }
                }
                Some(b'{') => {
                    self.enter(Open::Object {
                        names_from: self.names.len(),
                        set: None,
                    })?;
                    if self.tokens.peek_past_space() == Some(b'}') {
                        self.close();
                        return Ok(());
                    }
                    self.name()?;
                }
                Some(b'"') => {
                    if !self.tokens.string()?.whole {
                        self.fault_inside("unpaired surrogate in");
                    }
                    return Ok(());
                }
                Some(b'-' | b'0'..=b'9') => return self.number(),
                Some(b't') => return self.tokens.literal("true"),
                Some(b'f') => return self.tokens.literal("false"),
                Some(b'n') => return self.tokens.literal("null"),
                _ => return Err(self.tokens.expected("a value")),
            }
        }
    }

    /// Keep the fault of the value here, unless there is an earlier one.
    fn fault_inside(&mut self, what: &str) {
        if self.checked.inside.is_none() {
            self.checked.inside = Some(format!("{what} {}", self.place(self.open.len())));
        }
    }

    fn enter(&mut self, opened: Open<'t>) -> Result<(), String> {
        if self.open.len() == MAX_DEPTH {
            return Err(self.tokens.fault(&too_deep()));
        }
        self.open.push(opened);
        self.checked.depth = self.checked.depth.max(self.open.len());
        self.tokens.at += 1;
        Ok(())
    }

    fn close(&mut self) {
        if let Some(Open::Object { names_from, .. }) = self.open.pop() {
            self.names.truncate(names_from);
        }
        self.tokens.at += 1;
    }

    /// A member's name and the colon after it.
    fn name(&mut self) -> Result<(), String> {
        if self.tokens.peek_past_space() != Some(b'"') {
            return Err(self.tokens.expected("a name"));
        }
        let text = self.tokens.string()?;
        let name = if text.escaped && text.whole {
            Cow::Owned(
                text.decoded().map_err(|e| self.tokens.fault(&format!("invalid name: {e}")))?,
            )
        } else {
            Cow::Borrowed(text.inner())
        };
        let repeated = self.keep(name);
        if repeated || !text.whole {
            self.fault_in_name(text.whole);
        }
        if !self.tokens.take(b':') {
            return Err(self.tokens.expected("`:`"));
        }
        Ok(())
    }

    /// Keep the fault of the current name, unless there is an earlier one on
    /// its side: the name is there twice, or is not whole.
    fn fault_in_name(&mut self, whole: bool) {
        let outside = self.open.len() - 1;
        let earlier = match outside {
            0 => &self.checked.envelope,
            _ => &self.checked.inside,
        };
        // A text may have as many faults as names; only one is described.
        if earlier.is_some() {
            return;
        }
        let what = match self.names.last() {
            Some(name) if whole => format!("repeated name {} in", shown(name)),
            _ => "unpaired surrogate in a name of".to_string(),
        };
        let fault = Some(format!("{what} {}", self.place(outside)));
        match outside {
            0 => self.checked.envelope = fault,
            _ => self.checked.inside = fault,
        }
    }

    /// Make `name` the current name of the innermost object, and say whether
    /// that object has it already. A name that is not whole is kept as it is
    /// written, so that every open object has a current name.
    fn keep(&mut self, name: Cow<'t, str>) -> bool {
        let Some(Open::Object { names_from, set }) = self.open.last_mut() else {
            return false;
        };
        let given = &self.names[*names_from..];
        if set.is_none() && given.len() == SEARCHED_NAMES {
            *set = Some(given.iter().cloned().collect());
        }
        let repeated = match set {
            Some(set) => !set.insert(name.clone()),
            None => given.contains(&name),
        };
        match (set, self.names.last_mut()) {
            (Some(_), Some(current)) => *current = name,
            _ => self.names.push(name),
        }
        repeated
    }

    /// The place `level` levels deep on the way to where the reader is.
    fn place(&self, level: usize) -> String {
        if level == 0 {
            return "the outermost value".to_string();
        }
        let mut path = String::new();
        for depth in 0..level {
            if level > 2 * SHOWN_STEPS && (SHOWN_STEPS..level - SHOWN_STEPS).contains(&depth) {
                if depth == SHOWN_STEPS {
                    path.push('…');
                }
                continue;
            }
            match &self.open[depth] {
                Open::Array(index) => path.push_str(&format!("[{index}]")),
                Open::Object { .. } => {
                    let end = self.open[depth + 1..].iter().find_map(|open| match open {
                        Open::Object { names_from, .. } => Some(*names_from),
                        Open::Array(_) => None,
                    });
                    let name = &self.names[end.unwrap_or(self.names.len()) - 1];
                    if is_wire_identifier(name) && name.len() <= SHOWN_NAME {
                        if !path.is_empty() {
                            path.push('.');
                        }
                        path.push_str(name);
                    } else {
                        path.push_str(&format!("[{}]", shown(name)));
                    }
                }
            }
        }
        path
    }

    /// The number that starts here.
    fn number(&mut self) -> Result<(), String> {
        let token = self.tokens.number()?;
        if token == "-0" {
            self.checked.minus_zero = true;
        }
        // Below 10^308 whatever the digits, unless an exponent says otherwise.
        let may_overflow = token.len() > 308 || token.contains(['e', 'E']);
        if may_overflow && token.parse::<f64>().is_ok_and(f64::is_infinite) {
            self.fault_inside("number out of range in");
        }
        Ok(())
    }
}

/// `name` in quotes, cut when it is long.
pub(crate) fn shown(name: &str) -> String {
    match name.char_indices().nth(SHOWN_NAME) {
        None => format!("{name:?}"),
        Some((end, _)) => format!("{:?}…", &name[..end]),
    }
}

#[cfg(test)]
mod tests;
