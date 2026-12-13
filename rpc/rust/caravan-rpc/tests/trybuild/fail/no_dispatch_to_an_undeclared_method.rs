// The module that declares a wagon can reach its wire client's dispatch, but
// only for one of the trait's own methods: the dispatch takes a variant of the
// generated method enum, not a name, and the enum has no variant for a method
// the trait does not declare.
use caravan_rpc::__macro_support::serde_json;
use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

// A free string is not a method.
fn dispatch_by_name(client: &LedgerHttpClient) {
    let args = serde_json::Map::new();
    let _ = client.__caravan_dispatch_sync("refund", &args);
}

// A method the trait does not declare has no variant.
fn dispatch_an_undeclared_method(client: &LedgerHttpClient) {
    let args = serde_json::Map::new();
    let _ = client.__caravan_dispatch_sync(__caravan_ledger_wire_client::__CaravanMethod::refund, &args);
}

fn main() {}
