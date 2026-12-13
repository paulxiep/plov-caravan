// The trait the drift cases in `fail/description_drift_*` depart from, each
// in one place: it states what the file describes, and builds.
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
    fn relay(&self, from: String, to: String) -> Result<String, RelayError>;
}

fn main() {}
