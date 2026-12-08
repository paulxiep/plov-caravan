// A downstream crate cannot serve routes outside the one serving path: the
// registered routes need a value only the SDK makes, the unchecked
// conversions to an axum router and `serve_forever` are gone, and the
// factory callbacks that built routes from the registry are gone.
use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

fn main() {
    for factory in caravan_rpc::__macro_support::inventory::iter::<caravan_rpc::HttpServerFactory> {
        let _ = (factory.build_rpc_router_from_registry)();
        let _ = (factory.build_router_from_registry)();
        let _ = (factory.build_live_rpc_router)();
        let _ = (factory.build_router)(caravan_rpc::__macro_support::Sealed(()));
    }
}

async fn serve(router: caravan_rpc::server::RpcRouter) {
    let app = router.into_axum_router(None);
    let _ = caravan_rpc::server::serve_forever("127.0.0.1:8080".parse().unwrap(), app).await;
}
