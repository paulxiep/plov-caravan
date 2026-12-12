//! The required-field check of a described wagon (`wire/interface.md` §5): a
//! struct field the description lists in `required` must be present, as a value
//! or, when its type is nullable, as `null`. Serde alone accepts a missing key
//! for any `Option<T>` field, so without this check a required field that may
//! be null could be left out.
//!
//! A graph of [`Node`]s states the places in a value that hold a struct, with
//! each struct's fields and whether each is required. The graph is a set of
//! `static` items that refer to each other by address, so a recursive type is
//! a cycle in the graph and costs nothing to build. It comes from one of two
//! sources, and both feed the same check in the codec:
//!
//! - `#[wagon(description = "…")]` emits, for each argument its server handler
//!   decodes and for each result its client decodes, the graph the description
//!   states, leaving out the places that cannot hold a struct with a required
//!   field;
//! - `#[derive(WireShape)]` states each type's graph as
//!   [`WireType::PRESENCE`](super::shape::WireType::PRESENCE), which
//!   `#[derive(WagonError)]` uses to decode a declared error's details. A
//!   struct's fields come from its own derive, and its field types' graphs
//!   from theirs; a type that holds no struct is [`Node::Leaf`].
//!
//! [`decode`] decodes with the codec's one pass, which follows the graph in
//! step with the value: it descends only where the value itself does, so it
//! walks no deeper than the value is nested (the codec refuses a value nested
//! 128 levels deep), and a recursive type ends where its value ends. A struct
//! whose closing brace arrives with a required field not seen is refused,
//! naming the field, its struct and the path to it. A wagon with no
//! description decodes with [`crate::codec::from_wire_str`], as before.

use serde::de::DeserializeOwned;

use crate::codec::{self, CodecError};

/// A place in a value that can hold a struct with a required field.
#[derive(Debug)]
pub enum Node {
    /// A place that holds no struct: nothing to check there or below.
    Leaf,
    /// The node a function gives: how a derived struct's field refers to its
    /// type's graph. Taking a function's address evaluates nothing, so a
    /// recursive type's statics do not depend on their own values.
    Defer(fn() -> &'static Node),
    /// A list: the node of its elements.
    List(&'static Node),
    /// A map: the node of its values.
    Map(&'static Node),
    /// A struct.
    Struct(&'static Struct),
}

/// A described struct: its name in `$defs` and its fields.
#[derive(Debug)]
pub struct Struct {
    /// The name in the description's `$defs`, for messages.
    pub name: &'static str,
    /// Every field, in the description's order.
    pub fields: &'static [Field],
}

/// One field of a described struct.
#[derive(Debug)]
pub struct Field {
    /// The field's name on the wire.
    pub wire: &'static str,
    /// Whether the field must be present: listed in `required`.
    pub required: bool,
    /// The node of the field's value, or `None` when it cannot hold a struct
    /// with a required field.
    pub value: Option<&'static Node>,
}

impl Node {
    /// `self` with [`Node::Defer`] followed, or `None` for [`Node::Leaf`],
    /// where the codec checks nothing.
    pub(crate) fn live(&'static self) -> Option<&'static Node> {
        let mut node = self;
        loop {
            match node {
                Node::Leaf => return None,
                Node::Defer(next) => node = next(),
                _ => return Some(node),
            }
        }
    }
}

impl Struct {
    /// The field with wire name `wire`.
    pub(crate) fn field(&self, wire: &str) -> Option<&'static Field> {
        self.fields.iter().find(|f| f.wire == wire)
    }
}

/// Decode one Wire 2 value as [`codec::from_wire_str`] does, and refuse it when
/// a struct at a place `root` describes lacks a required field. The refusal is
/// [`CodecError::InvalidValue`], the error a value of the wrong type gives, so
/// the server answers `400 bad-argument` and the client reports a result that
/// does not decode.
pub fn decode<T: DeserializeOwned>(raw: &str, root: &'static Node) -> Result<T, CodecError> {
    codec::from_wire_str_described(raw, root)
}
