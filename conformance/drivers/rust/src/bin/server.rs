//! Conformance HTTP server entrypoint backed by `caravan-rpc`.

use std::net::SocketAddr;
use std::sync::Arc;

use caravan_conformance_rust::{Conformance, ConformanceImpl, build_conformance_rpc_router};
use caravan_rpc::provide;
use caravan_rpc::server::{
    AuthMode, DEFAULT_MAX_BODY_BYTES, parse_max_body_bytes_from_env, serve_forever,
};

fn parse_bind_addr() -> Result<SocketAddr, String> {
    if let Ok(raw) = std::env::var("CARAVAN_RPC_BIND_ADDR")
        && !raw.trim().is_empty()
    {
        return raw
            .trim()
            .parse()
            .map_err(|e| format!("invalid CARAVAN_RPC_BIND_ADDR {raw:?}: {e}"));
    }
    let port_str = std::env::var("PORT").unwrap_or_else(|_| "8080".to_string());
    let port: u16 = port_str
        .trim()
        .parse()
        .map_err(|e| format!("invalid PORT {port_str:?}: {e}"))?;
    Ok(SocketAddr::from(([127, 0, 0, 1], port)))
}

#[tokio::main]
async fn main() {
    let addr = match parse_bind_addr() {
        Ok(a) => a,
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(2);
        }
    };
    let secret = std::env::var("CARAVAN_RPC_SHARED_SECRET").ok();
    let max_body = match parse_max_body_bytes_from_env(DEFAULT_MAX_BODY_BYTES) {
        Ok(n) => n,
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(2);
        }
    };
    let downstream_url = std::env::var("CARAVAN_CONFORMANCE_DOWNSTREAM_URL").ok();

    let impl_arc: Arc<dyn Conformance> =
        Arc::new(ConformanceImpl::new(downstream_url, secret.clone()));
    provide::<dyn Conformance>(Arc::clone(&impl_arc));

    let auth_mode = match AuthMode::from_env() {
        Ok(Some(m)) => m,
        Ok(None) => AuthMode::Bearer,
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(2);
        }
    };

    let router = build_conformance_rpc_router(impl_arc)
        .with_auth_mode(auth_mode)
        .with_max_body_bytes(max_body)
        .into_axum_router(secret);

    if let Err(e) = serve_forever(addr, router).await {
        eprintln!("server error: {e}");
        std::process::exit(1);
    }
}
