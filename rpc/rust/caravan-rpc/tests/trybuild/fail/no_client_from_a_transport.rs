// The module that declares a wagon cannot put its wire client together around
// a transport: the client's only field is private to its generated module.
use caravan_rpc::__macro_support::Remote;
use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

fn build_a_client(remote: Remote) -> LedgerHttpClient {
    LedgerHttpClient { __caravan_remote: remote }
}

fn main() {}
