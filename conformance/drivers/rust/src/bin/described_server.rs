//! Conformance HTTP server for the described `Conformance` at `1.2.0`.
//!
//! The build compares the trait with the kit's published description, so the
//! binary exists only if they agree; it answers to `Conformance@1.2.0`. It
//! serves with `Serve`, so it listens where the start-up contract says:
//! `PORT`, else `CARAVAN_RPC_BIND_ADDR`, else `0.0.0.0:8080`, with tokens,
//! authentication and the body limit from the settings. Once bound it
//! announces `listening` on standard output, as the runner's server commands
//! do.

#[path = "../described/mod.rs"]
mod described;
#[path = "../listening.rs"]
mod listening;

use std::sync::Arc;

use caravan_rpc::{Serve, provide};

use described::{Conformance, ConformanceImpl};
use listening::announce_listening;

#[tokio::main]
async fn main() {
    // The downstream hop is a direct client with an explicit address and token.
    let downstream_url = std::env::var("CARAVAN_CONFORMANCE_DOWNSTREAM_URL").ok();
    let downstream_token = std::env::var("CARAVAN_RPC_SHARED_SECRET").ok();
    provide::<dyn Conformance>(Arc::new(ConformanceImpl::new(downstream_url, downstream_token)));

    if let Err(e) = Serve::new()
        .interface::<dyn Conformance>()
        .before_ready(announce_listening)
        .run()
        .await
    {
        eprintln!("server error: {e}");
        std::process::exit(1);
    }
}
