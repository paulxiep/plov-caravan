// The module that declares a wagon cannot reach its wire client's transport:
// the `__caravan_remote` field is private to the client's own generated module, and the
// transport sends a call only to the interface it was bound to, the one whose
// caller checks it passed (a dispatch names no interface).
use caravan_rpc::__macro_support::{Remote, serde_json};
use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

#[wagon]
pub trait Vault: Send + Sync {
    fn open(&self) -> Result<bool, RpcError>;
}

// Field access and a dispatch to another interface, from the declaring module.
fn borrow_the_transport(client: &LedgerHttpClient) {
    let args = serde_json::Map::new();
    let _ = &client.__caravan_remote;
    let _ = client.__caravan_remote.dispatch_sync("Vault", "open", &args);
}

// A transport takes no interface name.
fn dispatch_elsewhere(remote: &Remote) {
    let args = serde_json::Map::new();
    let _ = remote.dispatch_sync("Vault", "open", &args);
}

fn main() {}
