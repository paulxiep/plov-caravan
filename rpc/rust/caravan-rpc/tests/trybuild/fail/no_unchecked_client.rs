// A downstream crate cannot reach a callee without the caller checks: the
// wire client has no public constructor, its factory needs a value only the
// SDK makes, the raw dispatchers are private, and `peer_for` is gone.
use caravan_rpc::{PeerEntry, RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

fn main() {
    let _ = LedgerHttpClient::new("http://127.0.0.1:9");
    let _ = LedgerHttpClient::from_peer(PeerEntry::Http { url: "http://127.0.0.1:9".into() });
    let _ = caravan_rpc::peer_for("Ledger");
    let _ = caravan_rpc::dispatch::DispatchOptions::default();
    let _ = caravan_rpc::__macro_support::Remote::over;
    for factory in caravan_rpc::__macro_support::inventory::iter::<caravan_rpc::HttpAdapterFactory> {
        let _ = (factory.construct_with)(PeerEntry::Inproc, Default::default());
    }
}
