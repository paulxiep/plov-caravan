// A described default the Rust type that receives it cannot hold: the
// description's `integer` is wider than most Rust integer types, and its
// `number` than `f32`. Each number of a default is checked against the Rust
// type at its place, however deep: a struct's field, a list's element, a map's
// value, an `Option`, a struct in a list in a struct.
use std::collections::HashMap;

use caravan_rpc::{RpcError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Policy {
    pub retries: u8,
}

#[derive(Serialize, Deserialize, WireShape)]
pub struct Step {
    pub n: u8,
}

#[derive(Serialize, Deserialize, WireShape)]
pub struct Plan {
    pub steps: Vec<Step>,
}

#[wagon(description = "../descriptions/defaults-beyond-type.interface.json")]
pub trait Runner: Send + Sync {
    fn plain(&self, #[default(json = "300")] v: u8) -> Result<(), RpcError>;
    fn field(&self, #[default(json = "{\"retries\":300}")] v: Policy) -> Result<(), RpcError>;
    fn list(&self, #[default(json = "[1,70000]")] v: Vec<u16>) -> Result<(), RpcError>;
    fn map(&self, #[default(json = "{\"a\":1,\"b\":-129}")] v: HashMap<String, i8>) -> Result<(), RpcError>;
    fn option(&self, #[default(json = "256")] v: Option<u8>) -> Result<(), RpcError>;
    fn deep(&self, #[default(json = "{\"steps\":[{\"n\":1},{\"n\":999}]}")] v: Plan) -> Result<(), RpcError>;
    fn negative(&self, #[default(json = "-1")] v: u32) -> Result<(), RpcError>;
    fn wide(&self, #[default(json = "-2147483649")] v: i32) -> Result<(), RpcError>;
    fn unsigned(&self, #[default(json = "-1")] v: u64) -> Result<(), RpcError>;
    fn overflow(&self, #[default(json = "1e+40")] v: f32) -> Result<(), RpcError>;
    fn rounded(&self, #[default(json = "0.1")] v: f32) -> Result<(), RpcError>;
    // Each at the edge of its type: accepted.
    fn edges(
        &self,
        #[default(json = "255")] a: u8,
        #[default(json = "-128")] b: i8,
        #[default(json = "[65535]")] c: Vec<u16>,
        #[default = 0.5] d: f32,
        #[default(json = "9007199254740991")] e: u64,
        #[default(json = "-9007199254740991")] f: isize,
    ) -> Result<(), RpcError>;
}

fn main() {}
