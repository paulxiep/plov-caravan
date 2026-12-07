//! Runtime SDK for the [Caravan](https://github.com/paulxiep/caravan)
//! application-definition compiler speaking Caravan RPC Wire 2.
//!
//! A user declares a seam-interface trait, marks it with [`wagon`], registers a
//! concrete implementation via [`provide`], and dispatches through [`client`].
//! Dispatch mode (inproc / http / lambda) is read from `CARAVAN_RPC_PEERS`;
//! when unset, `client::<dyn I>()` returns the registered `Arc<dyn I>`
//! directly with zero overhead.
//!
//! ```ignore
//! use std::sync::Arc;
//! use caravan_rpc::{wagon, provide, client, RpcError};
//!
//! #[wagon]
//! pub trait Embedder: Send + Sync {
//!     fn embed(&self, text: &str) -> Result<Vec<f32>, RpcError>;
//! }
//!
//! struct InMemoryEmbedder;
//! impl Embedder for InMemoryEmbedder {
//!     fn embed(&self, _text: &str) -> Result<Vec<f32>, RpcError> {
//!         Ok(vec![0.0; 8])
//!     }
//! }
//!
//! provide::<dyn Embedder>(Arc::new(InMemoryEmbedder));
//! let v = client::<dyn Embedder>().embed("hello")?;
//! assert_eq!(v.len(), 8);
//! ```

#![forbid(unsafe_code)]

// `#[wagon]`-generated code emits `::caravan_rpc::...` paths. Re-alias the
// crate's own name so the macro works on traits declared internally (such as
// `resources::BlobStore` and `resources::MessageQueue`).
extern crate self as caravan_rpc;

use std::any::{Any, TypeId};
use std::collections::HashMap;
use std::sync::{Arc, OnceLock, RwLock};

pub use caravan_rpc_macros::wagon;

pub mod codec;
pub mod errors;
pub mod peers;
pub mod resources;
pub mod trace;

#[cfg(feature = "client")]
pub mod dispatch;

#[cfg(feature = "server")]
pub mod server;

pub use codec::Bytes;
pub use errors::{
    RpcAuthError, RpcContractError, RpcError, RpcRemoteError, RpcTransportError, WireError,
};
pub use peers::{PeerEntry, peer_for};
#[cfg(feature = "resources-rabbit")]
pub use resources::RabbitMQQueue;
#[cfg(feature = "resources-redis")]
pub use resources::RedisStreamQueue;
pub use resources::{
    BlobError, BlobStore, LocalFsBlobStore, MessageQueue, QueueError, auto_register_resources,
};
#[cfg(feature = "resources-aws")]
pub use resources::{S3BlobStore, SqsQueue};
pub use trace::{TraceContext, current_trace_context, with_trace_context};
#[cfg(any(feature = "client", feature = "server"))]
pub use trace::with_trace_context_async;

#[cfg(feature = "client")]
#[doc(hidden)]
#[macro_export]
macro_rules! __caravan_if_client {
    ($($tt:tt)*) => {
        $($tt)*
    };
}

#[cfg(not(feature = "client"))]
#[doc(hidden)]
#[macro_export]
macro_rules! __caravan_if_client {
    ($($tt:tt)*) => {};
}

#[cfg(feature = "server")]
#[doc(hidden)]
#[macro_export]
macro_rules! __caravan_if_server {
    ($($tt:tt)*) => {
        $($tt)*
    };
}

#[cfg(not(feature = "server"))]
#[doc(hidden)]
#[macro_export]
macro_rules! __caravan_if_server {
    ($($tt:tt)*) => {};
}

/// Internal re-exports for use by `#[wagon]`-generated code only.
/// Not a stable public API — names may change without notice.
#[doc(hidden)]
pub mod __macro_support {
    pub use crate::__caravan_if_client as if_client;
    pub use crate::__caravan_if_server as if_server;
    pub use async_trait;
    #[cfg(feature = "server")]
    pub use axum;
    pub use inventory;
    pub use serde;
    pub use serde_json;
    #[cfg(feature = "server")]
    pub use tokio;
}

/// Compile-time metadata registered via `inventory` for every `#[wagon]` trait
/// (including `#[wagon(local)]` / `#[wagon(identity)]`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct WagonMetadata {
    pub interface_name: &'static str,
    pub local_only: bool,
}

inventory::collect!(WagonMetadata);

/// Look up registered [`WagonMetadata`] by interface name.
pub fn wagon_metadata(interface_name: &str) -> Option<&'static WagonMetadata> {
    inventory::iter::<WagonMetadata>
        .into_iter()
        .find(|m| m.interface_name == interface_name)
}

/// Factory entry for a `#[wagon]` trait's remote client adapter.
pub struct HttpAdapterFactory {
    pub interface_name: &'static str,
    pub type_id_fn: fn() -> std::any::TypeId,
    pub construct: fn(peer: PeerEntry) -> Box<dyn Any + Send + Sync>,
}

inventory::collect!(HttpAdapterFactory);

fn lookup_http_factory<T: ?Sized + 'static>() -> Option<&'static HttpAdapterFactory> {
    let want = TypeId::of::<T>();
    inventory::iter::<HttpAdapterFactory>
        .into_iter()
        .find(|f| (f.type_id_fn)() == want)
}

/// Factory entry for a `#[wagon]` trait's server-side router.
#[cfg(feature = "server")]
pub struct HttpServerFactory {
    pub interface_name: &'static str,
    pub build_rpc_router_from_registry: fn() -> Result<crate::server::RpcRouter, &'static str>,
    pub build_router_from_registry:
        fn() -> Result<crate::__macro_support::axum::Router, &'static str>,
}

#[cfg(feature = "server")]
inventory::collect!(HttpServerFactory);

/// Run the user's main, OR start a peer HTTP / Lambda server based on
/// `CARAVAN_RPC_ROLE`.
#[cfg(feature = "server")]
pub async fn run_or_serve<F, Fut>(user_main: F) -> Result<(), RpcError>
where
    F: FnOnce() -> Fut,
    Fut: std::future::Future<Output = Result<(), RpcError>>,
{
    let role = std::env::var("CARAVAN_RPC_ROLE").unwrap_or_default();
    if let Some(iface_name) = role.strip_prefix("peer-") {
        let Some(factory) = inventory::iter::<HttpServerFactory>
            .into_iter()
            .find(|f| f.interface_name == iface_name)
        else {
            return Err(RpcContractError::new(
                0,
                codec::CODE_UNKNOWN_INTERFACE,
                format!(
                    "CARAVAN_RPC_ROLE={role:?} but no HttpServerFactory registered for {iface_name:?}"
                ),
            )
            .into());
        };
        let mut rpc_router = (factory.build_rpc_router_from_registry)().map_err(|msg| {
            RpcContractError::new(
                0,
                codec::CODE_INTERNAL,
                format!("peer {iface_name} failed to build router: {msg}"),
            )
        })?;

        if std::env::var("AWS_LAMBDA_RUNTIME_API").is_ok() {
            if std::env::var("CARAVAN_RPC_AUTH").is_err() {
                rpc_router = rpc_router.with_auth_mode(server::AuthMode::Provider);
            }
            let router = rpc_router.into_axum_router(peers::shared_secret());
            eprintln!("caravan peer {iface_name} serving via Lambda runtime");
            lambda_http::run(router)
                .await
                .map_err(|e| RpcTransportError::new(0, "", format!("lambda_http::run: {e}")))?;
            return Ok(());
        }

        let router = rpc_router.into_axum_router(peers::shared_secret());
        let bind_raw =
            std::env::var("CARAVAN_RPC_BIND_ADDR").unwrap_or_else(|_| "0.0.0.0:8080".to_string());
        let addr: std::net::SocketAddr = bind_raw.parse().map_err(|e| {
            RpcTransportError::new(
                0,
                "",
                format!("CARAVAN_RPC_BIND_ADDR ({bind_raw:?}) invalid SocketAddr: {e}"),
            )
        })?;
        eprintln!("caravan peer {iface_name} serving on {addr}");
        server::serve_forever(addr, router)
            .await
            .map_err(|e| RpcTransportError::new(0, "", format!("serve_forever: {e}")))?;
        Ok(())
    } else {
        user_main().await
    }
}

/// Version of this crate.
pub const VERSION: &str = env!("CARGO_PKG_VERSION");

type Registry = RwLock<HashMap<TypeId, Box<dyn Any + Send + Sync>>>;

fn registry() -> &'static Registry {
    static R: OnceLock<Registry> = OnceLock::new();
    R.get_or_init(|| RwLock::new(HashMap::new()))
}

/// Register `impl_` as the inproc provider for trait object `T`.
pub fn provide<T: ?Sized + Send + Sync + 'static>(impl_: Arc<T>) {
    let mut g = registry()
        .write()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.insert(
        TypeId::of::<T>(),
        Box::new(impl_) as Box<dyn Any + Send + Sync>,
    );
}

/// Return an `Arc<dyn T>` to dispatch through (inproc, HTTP, or Lambda).
pub fn client<T: ?Sized + Send + Sync + 'static>() -> Arc<T> {
    try_client::<T>().unwrap_or_else(|| {
        panic!(
            "no impl registered for type {}; call provide::<{}>(Arc::new(impl)) at startup",
            std::any::type_name::<T>(),
            std::any::type_name::<T>()
        )
    })
}

/// Return an `Arc<dyn T>` to dispatch through, or `None` if unavailable.
pub fn try_client<T: ?Sized + Send + Sync + 'static>() -> Option<Arc<T>> {
    if let Some(factory) = lookup_http_factory::<T>() {
        let serving_self = std::env::var("CARAVAN_RPC_ROLE")
            .ok()
            .and_then(|role| {
                role.strip_prefix("peer-")
                    .map(|iface| iface == factory.interface_name)
            })
            .unwrap_or(false);
        if !serving_self {
            match peer_for(factory.interface_name) {
                Some(entry @ PeerEntry::Http { .. })
                | Some(entry @ PeerEntry::Lambda { .. }) => {
                    let boxed = (factory.construct)(entry);
                    return boxed.downcast::<Arc<T>>().ok().map(|arc| *arc);
                }
                _ => {}
            }
        }
    }

    let g = registry()
        .read()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.get(&TypeId::of::<T>())
        .and_then(|entry| entry.downcast_ref::<Arc<T>>().cloned())
}

/// Whether an impl has been registered for trait object `T`.
pub fn is_provided<T: ?Sized + Send + Sync + 'static>() -> bool {
    let g = registry()
        .read()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.contains_key(&TypeId::of::<T>())
}

/// Reset the registry. Intended for test isolation only.
#[doc(hidden)]
pub fn __clear_registry_for_tests() {
    let mut g = registry()
        .write()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.clear();
}
