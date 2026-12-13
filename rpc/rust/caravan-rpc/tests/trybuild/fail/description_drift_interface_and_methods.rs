// The file's interface is `Drift`; this trait, `Other`, differs from it in
// more than its name, so the build states that the file describes another
// interface and does not advise a rename that would still fail.
use caravan_rpc::{RpcError, wagon};

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Other: Send + Sync {
    fn count(&self, n: i64) -> Result<i64, RpcError>;
    fn ping(&self) -> Result<i64, RpcError>;
}

fn main() {}
