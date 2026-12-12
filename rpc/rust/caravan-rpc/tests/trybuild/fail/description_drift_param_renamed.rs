// The file's second parameter of `relay` is `to`; the trait's is `dest`.
use caravan_rpc::{RpcError, WagonError, wagon};

#[derive(Debug, WagonError)]
pub enum RelayError {
    Gone { message: String },
    Other(RpcError),
}

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    fn count(&self, n: i64) -> Result<i64, RpcError>;
    fn ping(&self) -> Result<(), RpcError>;
    fn relay(&self, from: String, dest: String) -> Result<String, RelayError>;
}

fn main() {}
