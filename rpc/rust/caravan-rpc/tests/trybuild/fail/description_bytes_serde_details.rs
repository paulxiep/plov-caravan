// A declared error's details are written by Serde as they are, so a
// `Vec<u8>` in them is a list of integers, never bytes: each is refused,
// itself, in a list, in a map, in a `Box` or behind a type alias.
use std::collections::HashMap;

use caravan_rpc::{RpcError, WagonError};

pub type Raw = Vec<u8>;

#[derive(Debug, WagonError)]
pub enum UploadError {
    Plain { message: String, details: Vec<u8> },
    List { message: String, details: Vec<Vec<u8>> },
    Map { message: String, details: HashMap<String, Vec<u8>> },
    Boxed { message: String, details: Box<Vec<u8>> },
    Alias { message: String, details: Raw },
    Fine { message: String, details: caravan_rpc::Bytes },
    Other(RpcError),
}

fn main() {}
