// A downstream crate cannot build routes tied to one provider: the generated
// builders that took an impl are gone, and a router cannot be made by hand.
use std::sync::Arc;

use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

struct Fixed;

impl Ledger for Fixed {
    fn balance(&self) -> Result<i64, RpcError> {
        Ok(1)
    }
}

fn main() {
    let _ = build_ledger_rpc_router(Arc::new(Fixed));
    let _ = build_ledger_router(Arc::new(Fixed));
    let _ = caravan_rpc::server::RpcRouter::new(caravan_rpc::__macro_support::Sealed(()), "Ledger");
    let _ = caravan_rpc::server::ProviderSource::Fixed(Arc::new(Fixed) as Arc<dyn Ledger>);
}
