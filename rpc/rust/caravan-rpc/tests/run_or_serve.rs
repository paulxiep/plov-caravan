//! Verify `run_or_serve` runs user code with no role, and that every `#[wagon]`
//! trait registers its routes for the one serving path. (A serving role is
//! covered in `startup_contract.rs`, `run_or_serve_serves_the_peer_alias`.)

#![cfg(all(feature = "client", feature = "server"))]

use std::sync::Arc;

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

    // With no role nothing serves: a regression that served would wait
    // forever, so the call is given a deadline.
    let result: Result<(), caravan_rpc::RpcError> = tokio::time::timeout(
        std::time::Duration::from_secs(30),
        caravan_rpc::run_or_serve(|| async move {
            outcome2.store(true, std::sync::atomic::Ordering::SeqCst);
            Ok(())
        }),
    )
    .await
    .expect("run_or_serve with no role returns once user_main has run");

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
