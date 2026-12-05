//! Verify `run_or_serve` routes between user code and peer-serve mode based on
//! `CARAVAN_RPC_ROLE`, and verify `HttpServerFactory` inventory wiring.

#![cfg(all(feature = "client", feature = "server"))]

use std::sync::Arc;
use std::time::Duration;

use thiserror::Error;

use caravan_rpc::{RpcError, wagon};

#[derive(Debug, Clone, PartialEq, Error)]
pub enum RoSError {
    #[error("input text was empty")]
    Empty,
    #[error(transparent)]
    Rpc(#[from] RpcError),
}

#[wagon]
pub trait RoSEmbedder: Send + Sync {
    fn embed(&self, text: String) -> Result<Vec<f32>, RoSError>;
}

struct StubEmbedder;

impl RoSEmbedder for StubEmbedder {
    fn embed(&self, text: String) -> Result<Vec<f32>, RoSError> {
        if text.is_empty() {
            return Err(RoSError::Empty);
        }
        Ok(text.bytes().map(|b| b as f32).collect())
    }
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn run_or_serve_with_no_role_runs_user_main() {
    caravan_rpc::provide::<dyn RoSEmbedder>(Arc::new(StubEmbedder));

    let outcome = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
    let outcome2 = outcome.clone();

    let result: Result<(), caravan_rpc::RpcError> = caravan_rpc::run_or_serve(|| async move {
        outcome2.store(true, std::sync::atomic::Ordering::SeqCst);
        Ok(())
    })
    .await;

    assert!(result.is_ok(), "expected Ok from user_main");
    assert!(
        outcome.load(std::sync::atomic::Ordering::SeqCst),
        "user_main should have run"
    );
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn server_factory_inventory_has_entry_for_wagon_trait() {
    let found = caravan_rpc::__macro_support::inventory::iter::<caravan_rpc::HttpServerFactory>
        .into_iter()
        .any(|f| f.interface_name == "RoSEmbedder");
    assert!(found, "no HttpServerFactory found for RoSEmbedder");
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn server_factory_build_router_resolves_registered_impl() {
    caravan_rpc::provide::<dyn RoSEmbedder>(Arc::new(StubEmbedder));

    let factory = caravan_rpc::__macro_support::inventory::iter::<caravan_rpc::HttpServerFactory>
        .into_iter()
        .find(|f| f.interface_name == "RoSEmbedder")
        .expect("RoSEmbedder factory present");

    let _router =
        (factory.build_router_from_registry)().expect("router built from registered impl");

    let unknown = caravan_rpc::__macro_support::inventory::iter::<caravan_rpc::HttpServerFactory>
        .into_iter()
        .any(|f| f.interface_name == "ThisTraitDoesNotExist");
    assert!(!unknown);

    tokio::time::sleep(Duration::from_millis(1)).await;
}
