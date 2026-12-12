// The file's `count` returns an integer; the trait's returns a String.
use caravan_rpc::{RpcError, WagonError, wagon};

#[derive(Debug, WagonError)]
pub enum RelayError {
    Gone { message: String },
    Other(RpcError),
}

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    fn count(&self, n: i64) -> Result<String, RpcError>;
    fn ping(&self) -> Result<(), RpcError>;
    fn relay(&self, from: String, to: String) -> Result<String, RelayError>;
}

fn main() {}
