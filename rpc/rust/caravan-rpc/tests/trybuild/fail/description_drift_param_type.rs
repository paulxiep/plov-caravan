// The file's `count` takes an integer; the trait's takes a String.
use caravan_rpc::{RpcError, WagonError, wagon};

#[derive(Debug, WagonError)]
pub enum RelayError {
    Gone { message: String },
    Other(RpcError),
}

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    fn count(&self, n: String) -> Result<i64, RpcError>;
    fn ping(&self) -> Result<(), RpcError>;
    fn relay(&self, from: String, to: String) -> Result<String, RelayError>;
}

fn main() {}
