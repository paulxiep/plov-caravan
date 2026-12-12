// Outside the declaring module and its descendants (here, its parent), the
// wire client's dispatch is out of reach: the dispatch and its method enum
// are `pub(super)` items of a private generated module.
use caravan_rpc::__macro_support::serde_json;

mod wagons {
    use caravan_rpc::{RpcError, wagon};

    #[wagon]
    pub trait Ledger: Send + Sync {
        fn balance(&self) -> Result<i64, RpcError>;
    }
}

use wagons::LedgerHttpClient;

// The method enum is in a private module.
fn name_a_method() {
    let _ = wagons::__caravan_ledger_wire_client::__CaravanMethod::balance;
}

// The dispatch is private to the declaring module.
#[allow(unreachable_code)]
fn dispatch(client: &LedgerHttpClient, method: std::convert::Infallible) {
    let args = serde_json::Map::new();
    let _ = client.__caravan_dispatch_sync(match method {}, &args);
}

fn main() {}
