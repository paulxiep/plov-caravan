use std::fmt;

use caravan_rpc::wagon;

#[derive(Debug)]
pub struct PlainOnlyError;

impl fmt::Display for PlainOnlyError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("plain only")
    }
}

#[wagon]
pub trait MissingFromRpcError: Send + Sync {
    fn run(&self) -> Result<i32, PlainOnlyError>;
}

fn main() {}
