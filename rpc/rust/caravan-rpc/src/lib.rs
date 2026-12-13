//! Runtime SDK for the [Caravan](https://github.com/paulxiep/caravan)
//! application-definition compiler speaking Caravan RPC Wire 2.
//!
//! A user declares a seam-interface trait, marks it with [`wagon`], registers a
//! concrete implementation via [`provide`], and dispatches through [`client`].
//! How a process starts, what it serves, where it listens and how a caller
//! reaches a callee follow the start-up contract (`wire/startup-v2.md`): the
//! settings are read once, at the first of [`run`], serving in code, mounting,
//! function-adapter construction or client construction, and never again.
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
use std::time::Duration;

pub use caravan_rpc_macros::{WagonError, WireShape, include_interface, wagon};

pub mod codec;
pub mod errors;
mod interface;
pub mod peers;
pub mod resolve;
pub mod resources;
pub mod startup;
pub mod trace;

#[cfg(feature = "client")]
mod dispatch;

#[cfg(feature = "server")]
pub mod server;

#[cfg(feature = "server")]
pub mod function;

#[cfg(feature = "server")]
pub mod mount;

pub use codec::Bytes;
pub use errors::{
    RpcAuthError, RpcContractError, RpcError, RpcRemoteError, RpcTransportError, WireError,
};
pub use interface::export::{ExportError, export};
pub use peers::PeerEntry;
#[cfg(feature = "resources-rabbit")]
pub use resources::RabbitMQQueue;
#[cfg(feature = "resources-redis")]
pub use resources::RedisStreamQueue;
pub use resources::{
    BlobError, BlobStore, LocalFsBlobStore, MessageQueue, QueueError, auto_register_resources,
};
#[cfg(feature = "resources-aws")]
pub use resources::{S3BlobStore, SqsQueue};
pub use startup::{BuildError, StartupRefusal};
#[cfg(feature = "server")]
pub use startup::{Runner, Serve, ServingHandle, run};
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
    #[cfg(feature = "client")]
    pub use crate::startup::Remote;
    pub use crate::startup::ClientRoute;
    pub use async_trait;
    #[cfg(feature = "server")]
    pub use axum;
    pub use inventory;
    pub use serde;
    pub use serde_json;
    #[cfg(feature = "server")]
    pub use tokio;

    // A described wagon's support: what `#[wagon(description = "…")]`,
    // `#[derive(WireShape)]` and `#[derive(WagonError)]` emit calls.
    pub use crate::interface::{check, depth, digest, export, model, presence, shape, writer};

    // A wire client's failure, and how it becomes a method's error type.
    pub use crate::errors::{CallFailure, Convert, ConvertPlain, ConvertTyped, FromCallFailure};

    /// A value only this crate can make. Generated glue that would otherwise
    /// let code outside the serving path build a router takes one, so it
    /// cannot be called by hand.
    #[derive(Debug)]
    pub struct Sealed(pub(crate) ());

    /// The provider registered for `T` now: what a served route calls.
    #[cfg(feature = "server")]
    pub fn provider<T: ?Sized + Send + Sync + 'static>() -> Option<std::sync::Arc<T>> {
        crate::registered::<T>()
    }
}

/// Compile-time metadata registered via `inventory` for every `#[wagon]` trait
/// (including `#[wagon(local)]` / `#[wagon(identity)]`).
///
/// Later versions may add fields, so it cannot be built with a struct
/// expression outside this crate; read its fields.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
#[non_exhaustive]
pub struct WagonMetadata {
    /// The interface name on the wire.
    pub interface_name: &'static str,
    pub local_only: bool,
    /// The interface's version, from its description
    /// (`#[wagon(description = "…")]`); `None` for a wagon with no description.
    pub version: Option<&'static str>,
    /// Whether the wagon was compiled in an export build; read through
    /// [`WagonMetadata::__export_build`].
    export_build: bool,
}

impl WagonMetadata {
    /// Generated code only: both `#[wagon]` expansions build the metadata here,
    /// since a struct expression in the declaring crate cannot. The metadata
    /// is that of a checked build; see [`WagonMetadata::__in_export_build`].
    #[doc(hidden)]
    pub const fn __new(
        interface_name: &'static str,
        local_only: bool,
        version: Option<&'static str>,
    ) -> Self {
        Self {
            interface_name,
            local_only,
            version,
            export_build: false,
        }
    }

    /// Generated code only: the same metadata, marked as compiled in an
    /// export build. A described wagon's expansion calls this when
    /// `CARAVAN_EXPORT` is set to a non-empty value at its crate's build, the
    /// same rule that switches its checks off.
    #[doc(hidden)]
    pub const fn __in_export_build(self) -> Self {
        Self {
            export_build: true,
            ..self
        }
    }

    /// Whether this wagon was compiled in an export build: `true` only for a
    /// described wagon whose crate was built with `CARAVAN_EXPORT` set to a
    /// non-empty value. Such a binary may write its description and nothing
    /// else; serving and calling paths refuse it.
    #[doc(hidden)]
    pub const fn __export_build(&self) -> bool {
        self.export_build
    }
}

inventory::collect!(WagonMetadata);

/// Look up registered [`WagonMetadata`] by interface name.
pub fn wagon_metadata(interface_name: &str) -> Option<&'static WagonMetadata> {
    inventory::iter::<WagonMetadata>
        .into_iter()
        .find(|m| m.interface_name == interface_name)
}

/// Factory entry for a `#[wagon]` trait's wire client (`<Trait>HttpClient`).
///
/// Generated code only. Both constructors take a [`__macro_support::Remote`],
/// which only this crate makes, after the caller checks.
#[cfg(feature = "client")]
#[doc(hidden)]
pub struct HttpAdapterFactory {
    pub interface_name: &'static str,
    /// `TypeId::of::<dyn Trait>()`.
    pub type_id_fn: fn() -> std::any::TypeId,
    /// `TypeId::of::<TraitHttpClient>()`.
    pub client_type_id_fn: fn() -> std::any::TypeId,
    /// The wire client as an `Arc<dyn Trait>`.
    pub construct: fn(remote: __macro_support::Remote) -> Box<dyn Any + Send + Sync>,
    /// The wire client as an `Arc<TraitHttpClient>`, for its call builders.
    pub construct_client: fn(remote: __macro_support::Remote) -> Box<dyn Any + Send + Sync>,
}

#[cfg(feature = "client")]
inventory::collect!(HttpAdapterFactory);

/// Factory entry for a `#[wagon]` trait's client: an object that chooses its
/// target (the provider registered now, or the remote callee) at each call.
#[doc(hidden)]
pub struct WagonClientFactory {
    pub interface_name: &'static str,
    pub type_id_fn: fn() -> std::any::TypeId,
    pub construct: fn(route: startup::ClientRoute) -> Box<dyn Any + Send + Sync>,
}

inventory::collect!(WagonClientFactory);

/// Factory entry for a `#[wagon]` trait's routes. Generated code only: building
/// them takes a [`__macro_support::Sealed`] value, which only the one serving
/// path makes, after the serving checks.
#[cfg(feature = "server")]
#[doc(hidden)]
pub struct HttpServerFactory {
    pub interface_name: &'static str,
    /// Routes that call the provider registered for the interface at each call.
    pub build_router: fn(__macro_support::Sealed) -> crate::server::RpcRouter,
}

#[cfg(feature = "server")]
inventory::collect!(HttpServerFactory);

pub(crate) fn wire_wagon_name<T: ?Sized + 'static>() -> Option<&'static str> {
    client_factory::<T>().map(|f| f.interface_name)
}

fn client_factory<T: ?Sized + 'static>() -> Option<&'static WagonClientFactory> {
    let want = TypeId::of::<T>();
    inventory::iter::<WagonClientFactory>
        .into_iter()
        .find(|f| (f.type_id_fn)() == want)
}

#[cfg(feature = "client")]
pub(crate) fn http_adapter_factory(type_id: TypeId) -> Option<&'static HttpAdapterFactory> {
    inventory::iter::<HttpAdapterFactory>
        .into_iter()
        .find(|f| (f.type_id_fn)() == type_id)
}

/// The factory whose wire client type is `type_id`.
#[cfg(feature = "client")]
fn wire_client_type_factory(type_id: TypeId) -> Option<&'static HttpAdapterFactory> {
    inventory::iter::<HttpAdapterFactory>
        .into_iter()
        .find(|f| (f.client_type_id_fn)() == type_id)
}

/// The interface name a trait object type stands for: `dyn path::Name + Send`
/// is `Name`.
fn short_type_name(type_name: &str) -> &str {
    let t = type_name.trim();
    let t = t.strip_prefix("dyn ").unwrap_or(t);
    let t = t.split(" + ").next().unwrap_or(t);
    let t = t.split('<').next().unwrap_or(t);
    t.rsplit("::").next().unwrap_or(t).trim()
}

/// The wagon `T` stands for: a `#[wagon]` trait by its client factory, a
/// `#[wagon(local)]` trait by its declared name.
pub(crate) fn wagon_name<T: ?Sized + 'static>() -> Option<&'static str> {
    if let Some(name) = wire_wagon_name::<T>() {
        return Some(name);
    }
    let short = short_type_name(std::any::type_name::<T>());
    inventory::iter::<WagonMetadata>
        .into_iter()
        .find(|m| m.local_only && m.interface_name == short)
        .map(|m| m.interface_name)
}

/// Version of this crate.
pub const VERSION: &str = env!("CARGO_PKG_VERSION");

struct Provided {
    value: Box<dyn Any + Send + Sync>,
    short_name: &'static str,
}

type Registry = RwLock<HashMap<TypeId, Provided>>;

fn registry() -> &'static Registry {
    static R: OnceLock<Registry> = OnceLock::new();
    R.get_or_init(|| RwLock::new(HashMap::new()))
}

/// Register `impl_` as the inproc provider for trait object `T`.
///
/// A later `provide` for the same `T` replaces it: clients and served routes
/// call the provider registered when each call is made.
pub fn provide<T: ?Sized + Send + Sync + 'static>(impl_: Arc<T>) {
    let mut g = registry()
        .write()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.insert(
        TypeId::of::<T>(),
        Provided {
            value: Box::new(impl_) as Box<dyn Any + Send + Sync>,
            short_name: short_type_name(std::any::type_name::<T>()),
        },
    );
}

/// The provider registered for `T` now.
pub(crate) fn registered<T: ?Sized + Send + Sync + 'static>() -> Option<Arc<T>> {
    let g = registry()
        .read()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.get(&TypeId::of::<T>())
        .and_then(|entry| entry.value.downcast_ref::<Arc<T>>().cloned())
}

/// Whether a provider is registered for the wagon named `interface`.
///
/// A `#[wagon]` trait's provider is found by its trait object type only, never
/// by its name: a provider of another trait with the same name does not
/// count. A `#[wagon(local)]` trait has no generated type entry, so its
/// provider is found by the trait's declared name.
pub(crate) fn is_provided_name(interface: &str, local_only: bool) -> bool {
    let g = registry()
        .read()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    if !local_only {
        return inventory::iter::<WagonClientFactory>
            .into_iter()
            .filter(|f| f.interface_name == interface)
            .any(|f| g.contains_key(&(f.type_id_fn)()));
    }
    g.values().any(|p| p.short_name == interface)
}

/// Explicit client arguments, which win over the settings for that client only.
///
/// Its `Debug` output shows whether the token is set, never its value.
#[derive(Clone, Default, PartialEq, Eq)]
pub struct ClientOptions {
    pub url: Option<String>,
    pub token: Option<String>,
    pub timeout: Option<Duration>,
}

impl std::fmt::Debug for ClientOptions {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ClientOptions")
            .field("url", &self.url)
            .field("token", &resolve::redacted(&self.token))
            .field("timeout", &self.timeout)
            .finish()
    }
}

impl ClientOptions {
    /// No explicit arguments.
    pub fn new() -> Self {
        Self::default()
    }

    /// Call this base address, whatever the settings say.
    pub fn url(mut self, url: impl Into<String>) -> Self {
        self.url = Some(url.into());
        self
    }

    /// Send this bearer token, whatever the settings say.
    pub fn token(mut self, token: impl Into<String>) -> Self {
        self.token = Some(token.into());
        self
    }

    /// Use this timeout instead of the peer table's or the 30 s default.
    pub fn timeout(mut self, timeout: Duration) -> Self {
        self.timeout = Some(timeout);
        self
    }
}

/// Why [`client_with`] built no client.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum ClientError {
    /// The caller checks refused (`wire/startup-v2.md` §4.3).
    #[error(transparent)]
    Refused(#[from] StartupRefusal),
    /// A local-only or non-wagon type has no provider registered.
    #[error("no impl registered for type {0}; call provide::<{0}>(Arc::new(impl)) at startup")]
    NoProvider(&'static str),
    /// Explicit arguments were given for a type that is not a `#[wagon]` trait.
    #[error("{0} is not a #[wagon] trait; explicit client arguments need one")]
    NotAWagon(&'static str),
    /// A trait's wire client type was asked for, but its calls stay in process.
    #[error(
        "{0} is called in process here; its wire client needs a remote callee (an explicit url or a split setting)"
    )]
    NotRemote(&'static str),
}

/// Return a client for `T`, with explicit arguments that win over the settings
/// for this client only.
///
/// For a `#[wagon]` trait the client chooses its target when each method is
/// called: the provider registered then, or the callee the settings name. It
/// runs the caller checks now, against the wagons known now, and reads the
/// settings if nothing has read them yet.
///
/// `T` may also be a trait's generated wire client type, `<Trait>HttpClient`,
/// whose call builders (`<method>_call(...)`) leave an optional argument off
/// the wire when it is not set:
///
/// ```ignore
/// let billing = client_with::<BillingHttpClient>(ClientOptions::new().url("http://billing:8080"))?;
/// let receipt = billing.charge_call(500).send()?; // `currency` is not sent
/// ```
///
/// It runs the same caller checks, and each call goes to the remote callee
/// they name when it is made; it is `ClientError::NotRemote` when the callee
/// is in process. There is no other way to build a wire client.
///
/// For a `#[wagon(local)]` trait the client is the provider registered when it
/// is built, not a call-time client: a local-only trait may return borrowed
/// values, which no proxy can forward. Building it before `provide` is an
/// error, and a client built before the provider is replaced keeps the old one.
pub fn client_with<T: ?Sized + Send + Sync + 'static>(
    options: ClientOptions,
) -> Result<Arc<T>, ClientError> {
    #[cfg(feature = "client")]
    if let Some(factory) = wire_client_type_factory(TypeId::of::<T>()) {
        // The trait's wire client: the caller checks run now, and each call
        // goes to the remote callee the route names when it is made.
        let route = startup::ClientRoute::new(factory.interface_name, options)?;
        if !route.callee()?.is_remote() {
            return Err(ClientError::NotRemote(factory.interface_name));
        }
        return (factory.construct_client)(startup::Remote::over(route))
            .downcast::<Arc<T>>()
            .map(|arc| *arc)
            .map_err(|_| ClientError::NotAWagon(std::any::type_name::<T>()));
    }
    if let Some(factory) = client_factory::<T>() {
        let route = startup::ClientRoute::new(factory.interface_name, options)?;
        let boxed = (factory.construct)(route);
        return boxed
            .downcast::<Arc<T>>()
            .map(|arc| *arc)
            .map_err(|_| ClientError::NotAWagon(std::any::type_name::<T>()));
    }
    if let Some(name) = wagon_name::<T>() {
        // A local-only wagon: the caller checks refuse any setting that splits it.
        startup::check_client(name, &options)?;
    } else if options != ClientOptions::default() {
        return Err(ClientError::NotAWagon(std::any::type_name::<T>()));
    }
    registered::<T>().ok_or(ClientError::NoProvider(std::any::type_name::<T>()))
}

/// The route of a `#[wagon]` trait's client with no explicit arguments: the
/// caller checks run now, and a refusal panics with the refusal line.
fn default_route(factory: &WagonClientFactory) -> startup::ClientRoute {
    match startup::ClientRoute::new(factory.interface_name, ClientOptions::default()) {
        Ok(route) => route,
        Err(refusal) => panic!("{}", refusal.line()),
    }
}

/// The call-time client over `route`.
fn wagon_client<T: ?Sized + Send + Sync + 'static>(
    factory: &WagonClientFactory,
    route: startup::ClientRoute,
) -> Option<Arc<T>> {
    (factory.construct)(route)
        .downcast::<Arc<T>>()
        .ok()
        .map(|arc| *arc)
}

/// Return an `Arc<dyn T>` to dispatch through (in process, HTTP, or a function).
///
/// For a `#[wagon]` trait this is the client that chooses its target when each
/// method is called, whether or not a provider is registered yet: a `provide`
/// made after `client()` is served (`wire/startup-v2.md` §4.1), and a call that
/// stays in process with no provider registered returns an error naming the
/// missing provider.
///
/// # Panics
///
/// When the caller checks refuse (the message is the refusal line), or, for a
/// type that is not a `#[wagon]` trait (a `#[wagon(local)]` trait or a plain
/// trait object), when no provider is registered.
///
/// A `#[wagon(local)]` trait's client is the provider registered when it is
/// built (see [`client_with`]): build it after `provide`, and build it again to
/// reach a replacement.
pub fn client<T: ?Sized + Send + Sync + 'static>() -> Arc<T> {
    let no_impl = || -> ! {
        panic!(
            "no impl registered for type {}; call provide::<{}>(Arc::new(impl)) at startup",
            std::any::type_name::<T>(),
            std::any::type_name::<T>()
        )
    };
    if let Some(factory) = client_factory::<T>() {
        return wagon_client::<T>(factory, default_route(factory)).unwrap_or_else(|| no_impl());
    }
    match client_with::<T>(ClientOptions::default()) {
        Ok(c) => c,
        Err(ClientError::Refused(refusal)) => panic!("{}", refusal.line()),
        Err(ClientError::NotRemote(name)) => panic!("{}", ClientError::NotRemote(name)),
        Err(_) => no_impl(),
    }
}

/// Return an `Arc<dyn T>` to dispatch through, or `None` when the client would
/// call in process now and no provider is registered now.
///
/// This is the optional-seam form, and its meaning is unchanged: unlike
/// [`client`], it checks for a provider when it is called and answers `None`
/// rather than a client whose calls would fail. A client it returns still
/// chooses its target at each call.
///
/// # Panics
///
/// When the caller checks refuse; the message is the refusal line.
pub fn try_client<T: ?Sized + Send + Sync + 'static>() -> Option<Arc<T>> {
    if let Some(factory) = client_factory::<T>() {
        let route = default_route(factory);
        // A client that would call in process needs a provider now.
        if route.is_local_now() && registered::<T>().is_none() {
            return None;
        }
        return wagon_client::<T>(factory, route);
    }
    match client_with::<T>(ClientOptions::default()) {
        Ok(c) => Some(c),
        Err(ClientError::Refused(refusal)) => panic!("{}", refusal.line()),
        Err(_) => None,
    }
}

/// Whether an impl has been registered for trait object `T`.
pub fn is_provided<T: ?Sized + Send + Sync + 'static>() -> bool {
    let g = registry()
        .read()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    g.contains_key(&TypeId::of::<T>())
}

/// Run the user's main, or serve, as `CARAVAN_RPC_ROLE` says.
///
/// A thin adapter over [`run`], kept for applications written before the
/// start-up contract: `peer-<I>` is read as `serve:<I>`. With no role it
/// returns what `user_main` returns; with a serving role the process serves
/// and exits with the contract's status, and a refusal exits `2`.
///
/// One compatibility rule stays here, and not in [`run`]: under a function
/// platform's runtime (`AWS_LAMBDA_RUNTIME_API` set), a `serve:` or `peer-<I>`
/// role serves through the function adapter, as `run_or_serve` did before the
/// start-up contract. Any other role takes [`run`]'s process path, so a
/// `main+serve:` role still runs `user_main`.
#[cfg(feature = "server")]
pub async fn run_or_serve<F, Fut>(user_main: F) -> Result<(), RpcError>
where
    F: FnOnce() -> Fut,
    Fut: std::future::Future<Output = Result<(), RpcError>>,
{
    startup::run_or_serve_compat(user_main).await
}

#[cfg(test)]
mod tests {
    use super::short_type_name;

    #[test]
    fn short_names() {
        assert_eq!(short_type_name("dyn registry::LocalCounter"), "LocalCounter");
        assert_eq!(short_type_name("dyn a::b::Cache + core::marker::Send"), "Cache");
        assert_eq!(short_type_name("Plain"), "Plain");
    }
}
