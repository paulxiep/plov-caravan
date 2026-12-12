// A `Vec<u8>` in a struct field is bytes on the wire only under the SDK's
// base64 adapter, on a field that is itself a `Vec<u8>` (or an
// `Option<Vec<u8>>`). Anywhere else Serde writes it as a list of integers, so
// each such field is refused, whether the derive can see the `Vec<u8>` or
// only its type can: inside a list, a map, an `Option` or a `Box`, or behind
// a type alias. A field the derive sees as a `Vec<u8>`, spelled with a path,
// is told the adapter or `caravan_rpc::Bytes`; one behind an alias is told
// `caravan_rpc::Bytes` alone, since the adapter is refused there.
use std::collections::{BTreeMap, HashMap};

use caravan_rpc::WireShape;
use serde::{Deserialize, Serialize};

pub type Raw = Vec<u8>;

#[derive(Serialize, Deserialize, WireShape)]
pub struct Note {
    pub list: Vec<Vec<u8>>,
    pub maybe_list: Option<Vec<Vec<u8>>>,
    pub map: HashMap<String, Vec<u8>>,
    pub tree: BTreeMap<String, Vec<u8>>,
    pub boxed: Box<Vec<u8>>,
    pub alias: Raw,
    pub deep: Vec<HashMap<String, Option<Vec<u8>>>>,
}

#[derive(Serialize, Deserialize, WireShape)]
pub struct Spelled {
    pub spelled: Vec<core::primitive::u8>,
}

#[derive(Serialize, Deserialize, WireShape)]
pub struct Aliased {
    #[serde(with = "caravan_rpc::codec::base64_bytes")]
    pub alias: Raw,
}

// The adapter is the SDK's only by its full path: a module of the same name
// could write the bytes as anything.
mod base64_bytes {
    pub use caravan_rpc::codec::base64_bytes::*;
}

#[derive(Serialize, Deserialize, WireShape)]
pub struct Short {
    #[serde(with = "base64_bytes")]
    pub data: Vec<u8>,
}

fn main() {}
