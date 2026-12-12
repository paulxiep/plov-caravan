// The SDK's base64 adapter on a field whose `Vec` and `u8` are written by
// their paths, and `skip_serializing_if` named by its rooted `core` path: the
// derive takes each spelling of the same std types and function.
use caravan_rpc::WireShape;
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Note {
    #[serde(with = "caravan_rpc::codec::base64_bytes")]
    pub data: std::vec::Vec<core::primitive::u8>,
    #[serde(with = "caravan_rpc::codec::base64_bytes")]
    pub rooted: Vec<::std::primitive::u8>,
    #[serde(default, skip_serializing_if = "::core::option::Option::is_none")]
    pub maybe: Option<i64>,
}

fn main() {
    let note = Note { data: vec![72, 105], rooted: vec![1], maybe: None };
    assert_eq!(note.data.len() + note.rooted.len(), 3);
    assert!(note.maybe.is_none());
}
