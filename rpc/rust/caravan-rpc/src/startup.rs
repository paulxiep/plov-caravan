//! Start-up runtime: the only part of the SDK that reads the process settings,
//! gathers registrations, owns the active serving set, opens sockets and
//! handles signals (`wire/startup-v2.md`).
//!
//! It feeds the pure resolver ([`crate::resolve`]) and acts on its answer:
//!
//! * the settings are read once, into a [`OnceLock`] snapshot, at the first of
//!   [`run`], serving in code ([`Serve`]), mounting ([`crate::mount`]),
//!   function-adapter construction ([`crate::function`]) or client
//!   construction, and never again;
//! * each client construction runs the caller checks against the wagons known
//!   then, and each client method chooses its target when it is called;
//! * [`run`], [`Serve`] and mounting run the serving checks (the boot checks)
//!   against the registrations made by then, before any socket opens;
//! * a refusal prints `caravan-rpc: refused: <code>: <names>` on standard
//!   error and exits with status 2 (a mount and the function adapter return it
//!   inside a [`BuildError`] instead, since the application owns the process).

use std::any::Any;
use std::collections::BTreeMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex, MutexGuard, OnceLock};

use crate::resolve::{
    self, Callee, ClientArgs, Explicit, Inputs, Phase, Refusal, Registration, Runtime, Settings,
};
use crate::{ClientOptions, RpcContractError, RpcError, RpcTransportError, WagonMetadata};

/// A refusal of the start-up contract: its code, the names that fail it, and
/// the one refusal line.
pub type StartupRefusal = Refusal;

// ---------------------------------------------------------------------------
// Settings and registrations
// ---------------------------------------------------------------------------

static SETTINGS: OnceLock<Settings> = OnceLock::new();

/// The process settings, read from the environment once, at first use.
///
/// A later change to the environment is not seen by anything in the process.
///
/// A variable whose name is not valid UTF-8 is not a setting: no setting has
/// such a name. A value that is not valid UTF-8 is kept, with each invalid
/// sequence replaced by U+FFFD, so it is never skipped silently: no setting's
/// grammar accepts it, and a known setting with such a value is refused as
/// invalid (`bind-invalid` for `PORT`, `role-invalid` for `CARAVAN_RPC_ROLE`,
/// and so on). A credential with such a value fails the credential grammar,
/// so it is refused as `token-invalid` when it is the one selected
/// (`wire/startup-v2.md` §7.4).
pub fn settings() -> &'static Settings {
    SETTINGS.get_or_init(|| {
        std::env::vars_os()
            .filter_map(|(name, value)| {
                let name = name.into_string().ok()?;
                let value = value
                    .into_string()
                    .unwrap_or_else(|raw| raw.to_string_lossy().into_owned());
                Some((name, value))
            })
            .collect()
    })
}

/// One setting from the snapshot; empty is the same as unset.
#[cfg(any(feature = "client", feature = "server"))]
pub(crate) fn setting(name: &str) -> Option<&'static str> {
    settings()
        .get(name)
        .map(String::as_str)
        .filter(|v| !v.is_empty())
}

/// Every wagon this process knows now: declared by `#[wagon]`, provided or not.
pub fn registrations() -> Vec<Registration> {
    inventory::iter::<WagonMetadata>
        .into_iter()
        .map(|m| Registration {
            interface: m.interface_name.to_string(),
            provided: crate::is_provided_name(m.interface_name),
            version: m.version.map(str::to_owned),
        })
        .collect()
}

/// The first wagon (by name) in this executable that was compiled in an
/// export build, if any. The mark is part of the binary; nothing here reads the
/// environment.
#[cfg(any(feature = "server", test))]
pub(crate) fn export_build_wagon() -> Option<&'static str> {
    inventory::iter::<WagonMetadata>
        .into_iter()
        .filter(|m| m.__export_build())
        .map(|m| m.interface_name)
        .min()
}

/// The one line that says why an executable compiled in an export build will
/// not `action` (serve or call). It is not a start-up refusal.
pub(crate) fn export_build_line(action: &str, wagon: &str) -> String {
    format!(
        "caravan-rpc: cannot {action}: this executable was built with CARAVAN_EXPORT set (wagon {wagon}); \
         such a build only writes the interface description; build again without CARAVAN_EXPORT"
    )
}

/// The line for an entry that serves, when this executable must not.
#[cfg(feature = "server")]
pub(crate) fn export_build_serve_line() -> Option<String> {
    export_build_wagon().map(|wagon| export_build_line("serve", wagon))
}

/// Why [`crate::mount::Mount::build`] or
/// [`crate::function::FunctionAdapter::build`] built nothing. The application
/// owns the process, so both return this instead of printing and exiting.
///
/// Callers that read the refusal's `code`, `names` or `line()` match
/// [`BuildError::Refused`] first, or call [`BuildError::refusal`].
#[derive(Debug, Clone, PartialEq, Eq)]
#[non_exhaustive]
pub enum BuildError {
    /// A start-up refusal of the serving checks, as it was before this type
    /// existed: its code, names and line are the refusal's own.
    Refused(StartupRefusal),
    /// The executable contains a wagon compiled in an export build, a build
    /// that only writes the interface description. Nothing was prepared,
    /// registered or served.
    #[non_exhaustive]
    ExportBuild {
        /// The first marked wagon, by name.
        wagon: String,
    },
}

impl BuildError {
    /// The start-up refusal, when this is one.
    pub fn refusal(&self) -> Option<&StartupRefusal> {
        match self {
            BuildError::Refused(refusal) => Some(refusal),
            BuildError::ExportBuild { .. } => None,
        }
    }

    /// The export-build error, when the executable must not serve. Both
    /// builders call it before they read a setting or prepare anything.
    #[cfg(feature = "server")]
    pub(crate) fn check_export_build() -> Result<(), BuildError> {
        match export_build_wagon() {
            Some(wagon) => Err(BuildError::ExportBuild {
                wagon: wagon.to_owned(),
            }),
            None => Ok(()),
        }
    }
}

impl std::fmt::Display for BuildError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            BuildError::Refused(refusal) => f.write_str(&refusal.line()),
            BuildError::ExportBuild { wagon } => f.write_str(&export_build_line("serve", wagon)),
        }
    }
}

// The refusal's line is already this error's message, so the refusal is not
// also its `source()`: an error chain would print it twice.
impl std::error::Error for BuildError {}

impl From<StartupRefusal> for BuildError {
    fn from(refusal: StartupRefusal) -> Self {
        BuildError::Refused(refusal)
    }
}

// ---------------------------------------------------------------------------
// The active serving set
// ---------------------------------------------------------------------------

struct ServingState {
    /// Interfaces served now, counted per active owner (a listener, a mount, a
    /// function handler). `None` until serving first begins; from then on this
    /// set, not the role, says what is local to the process.
    counts: Option<BTreeMap<String, usize>>,
    /// Changes only when the serving state is forgotten (tests): an owner that
    /// acquired before then has nothing left to release.
    #[cfg_attr(not(feature = "server"), allow(dead_code))]
    epoch: u64,
}

static SERVING: Mutex<ServingState> = Mutex::new(ServingState {
    counts: None,
    epoch: 0,
});

/// Changes whenever what the process serves changes.
static SERVING_GENERATION: AtomicU64 = AtomicU64::new(0);

fn serving_state() -> MutexGuard<'static, ServingState> {
    SERVING.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
}

/// The interfaces served now (`None` before serving has begun), and the
/// generation that set belongs to.
fn serving_now() -> (Option<Vec<String>>, u64) {
    let state = serving_state();
    let generation = SERVING_GENERATION.load(Ordering::SeqCst);
    let names = state.counts.as_ref().map(|counts| {
        counts
            .iter()
            .filter(|(_, c)| **c > 0)
            .map(|(n, _)| n.clone())
            .collect()
    });
    (names, generation)
}

/// One active owner of the interfaces it serves. Dropping it releases them
/// exactly once; another active owner keeps an interface served.
#[cfg(feature = "server")]
#[derive(Debug)]
pub(crate) struct ServingOwner {
    names: Vec<String>,
    epoch: u64,
}

#[cfg(feature = "server")]
impl ServingOwner {
    /// An owner starts serving `names`.
    pub(crate) fn acquire(names: &[String]) -> Self {
        let mut state = serving_state();
        let counts = state.counts.get_or_insert_with(BTreeMap::new);
        for name in names {
            *counts.entry(name.clone()).or_insert(0) += 1;
        }
        SERVING_GENERATION.fetch_add(1, Ordering::SeqCst);
        Self {
            names: names.to_vec(),
            epoch: state.epoch,
        }
    }
}

#[cfg(feature = "server")]
impl Drop for ServingOwner {
    fn drop(&mut self) {
        let mut state = serving_state();
        // A release from before the serving state was forgotten is ignored.
        if self.epoch != state.epoch {
            return;
        }
        if let Some(counts) = state.counts.as_mut() {
            for name in &self.names {
                match counts.get_mut(name) {
                    Some(c) if *c > 1 => *c -= 1,
                    _ => {
                        counts.remove(name);
                    }
                }
            }
        }
        SERVING_GENERATION.fetch_add(1, Ordering::SeqCst);
    }
}

/// The interfaces this process serves now, or `None` before serving began.
#[doc(hidden)]
pub fn __serving_now() -> Option<Vec<String>> {
    serving_now().0
}

/// Forget the serving state, as a new process would. This crate's own unit
/// tests only: owners that acquired before the reset release nothing
/// afterwards. Ordinary builds do not have it; integration tests that need a
/// clean serving state run in a fresh process.
#[cfg(all(test, feature = "server"))]
pub(crate) fn reset_serving_for_tests() {
    let mut state = serving_state();
    state.counts = None;
    state.epoch += 1;
    SERVING_GENERATION.fetch_add(1, Ordering::SeqCst);
}

// ---------------------------------------------------------------------------
// Callers
// ---------------------------------------------------------------------------

fn client_args(options: &ClientOptions) -> ClientArgs {
    ClientArgs {
        url: options.url.clone(),
        token: options.token.clone(),
        timeout_ms: options.timeout.map(|d| d.as_secs_f64() * 1000.0),
    }
}

/// The caller checks for a client of `interface`, against the wagons known now
/// and the serving set now: the callee and the serving generation it is for.
fn resolve_client(interface: &str, options: &ClientOptions) -> Result<(Callee, u64), Refusal> {
    let (serving, generation) = serving_now();
    let registrations = registrations();
    let mut explicit = Explicit::default();
    explicit
        .clients
        .insert(interface.to_string(), client_args(options));
    let snapshot = resolve::resolve(Inputs {
        settings: settings(),
        runtime: Runtime::Process,
        phase: &Phase::Client { serving },
        registrations: &registrations,
        explicit: &explicit,
    })?;
    // The resolver checked the credential this client would send (check 13).
    let callee = snapshot
        .clients
        .get(interface)
        .cloned()
        .unwrap_or_else(|| unreachable!("the resolver answers for every explicit client"));
    Ok((callee, generation))
}

/// Why a split client has no remote adapter.
#[cfg(feature = "client")]
const NO_REMOTE: &str = "no remote client adapter is registered for it";
#[cfg(not(feature = "client"))]
const NO_REMOTE: &str = "this build cannot reach it (the client feature is off)";

struct Decision {
    generation: u64,
    callee: Callee,
    /// The remote adapter for this decision, built at its first call.
    remote: OnceLock<Option<Arc<dyn Any + Send + Sync>>>,
}

/// What a `#[wagon]` client asks at each call: where the call goes now.
///
/// The decision depends on the settings (read once), the wagons known and what
/// the process serves when the method is called. Each client keeps its own
/// current decision, made again when the serving set changes. Only this crate
/// makes one, after the caller checks.
#[doc(hidden)]
pub struct ClientRoute {
    interface: &'static str,
    options: ClientOptions,
    decision: Mutex<Option<Arc<Decision>>>,
}

impl std::fmt::Debug for ClientRoute {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ClientRoute")
            .field("interface", &self.interface)
            .finish_non_exhaustive()
    }
}

impl ClientRoute {
    /// Run the caller checks now; the route then decides again at each call.
    pub(crate) fn new(interface: &'static str, options: ClientOptions) -> Result<Self, Refusal> {
        let route = Self {
            interface,
            options,
            decision: Mutex::new(None),
        };
        route.decide()?;
        Ok(route)
    }

    /// The current decision, made again when the serving generation changes.
    /// Callers use the one decision returned: another thread may replace it.
    fn decide(&self) -> Result<Arc<Decision>, Refusal> {
        let generation = SERVING_GENERATION.load(Ordering::SeqCst);
        {
            let held = self
                .decision
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            if let Some(d) = held.as_ref()
                && d.generation == generation
            {
                return Ok(Arc::clone(d));
            }
        }
        let (callee, generation) = resolve_client(self.interface, &self.options)?;
        let decision = Arc::new(Decision {
            generation,
            callee,
            remote: OnceLock::new(),
        });
        *self
            .decision
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner()) = Some(Arc::clone(&decision));
        Ok(decision)
    }

    fn refused(refusal: Refusal) -> RpcError {
        RpcError::Contract(RpcContractError::new(0, "refused", refusal.line()))
    }

    /// The callee a call made now would reach.
    pub fn callee(&self) -> Result<Callee, Refusal> {
        self.decide().map(|d| d.callee.clone())
    }

    /// Whether a call made now stays in process.
    pub fn is_local_now(&self) -> bool {
        self.decide().is_ok_and(|d| !d.callee.is_remote())
    }

    /// Where a call made now goes: the provider registered now, or the remote
    /// adapter for the callee the settings name.
    pub fn target<T: ?Sized + Send + Sync + 'static>(&self) -> Result<Arc<T>, RpcError> {
        let decision = self.decide().map_err(Self::refused)?;
        if !decision.callee.is_remote() {
            // A missing provider is reported when a method is called.
            return crate::registered::<T>().ok_or_else(|| {
                RpcTransportError::new(
                    0,
                    "",
                    format!(
                        "{0} has no provider in this process: provide one where {0} is declared, or name a remote one in {1}{2}",
                        self.interface,
                        resolve::PEER_PREFIX,
                        resolve::setting_suffix(self.interface)
                    ),
                )
                .into()
            });
        }
        let remote = decision
            .remote
            .get_or_init(|| self.remote_adapter::<T>(&decision.callee));
        remote
            .as_ref()
            .and_then(|any| any.downcast_ref::<Arc<T>>().cloned())
            .ok_or_else(|| {
                RpcTransportError::new(0, "", format!("{} is split, but {}", self.interface, NO_REMOTE))
                    .into()
            })
    }

    /// The address, token and timeout a remote call to `callee` uses.
    #[cfg(feature = "client")]
    fn endpoint(&self, callee: &Callee) -> Option<crate::dispatch::Endpoint> {
        use crate::dispatch::{DispatchOptions, Endpoint};
        use crate::resolve::TokenSource;
        let millis = |ms: f64| std::time::Duration::from_secs_f64(ms / 1000.0);
        match callee {
            Callee::Http {
                url,
                token_from,
                timeout_ms,
                ..
            } => {
                let token = match token_from {
                    None => None,
                    Some(TokenSource::Explicit) => self.options.token.clone(),
                    Some(TokenSource::Setting(name)) => setting(name).map(str::to_string),
                };
                Some(Endpoint {
                    peer: crate::PeerEntry::Http { url: url.clone() },
                    options: DispatchOptions {
                        token,
                        timeout: Some(millis(*timeout_ms)),
                    },
                })
            }
            Callee::Function {
                url, timeout_ms, ..
            } => Some(Endpoint {
                peer: crate::PeerEntry::Lambda {
                    function_url: url.clone(),
                },
                options: DispatchOptions {
                    token: None,
                    timeout: Some(millis(*timeout_ms)),
                },
            }),
            Callee::Local { .. } => None,
        }
    }

    #[cfg(feature = "client")]
    fn remote_adapter<T: ?Sized + Send + Sync + 'static>(
        &self,
        callee: &Callee,
    ) -> Option<Arc<dyn Any + Send + Sync>> {
        let factory = crate::http_adapter_factory(std::any::TypeId::of::<T>())?;
        let endpoint = self.endpoint(callee)?;
        Some(Arc::from((factory.construct)(Remote {
            interface: self.interface,
            target: RemoteTarget::Fixed(endpoint),
        })))
    }

    #[cfg(not(feature = "client"))]
    fn remote_adapter<T: ?Sized + Send + Sync + 'static>(
        &self,
        _callee: &Callee,
    ) -> Option<Arc<dyn Any + Send + Sync>> {
        None
    }
}

/// Where a generated wire client sends its calls: one interface, the one whose
/// caller checks it passed, and the way to reach it.
///
/// Only this crate makes one: for a client's current remote decision, or over
/// a checked route ([`crate::client_with`] for a trait's wire client type).
/// Generated code cannot be handed an address by hand, and a dispatch names a
/// method only: the interface is the one bound here. The generated client
/// keeps it in a private field of its own module, out of reach of the module
/// that declares the trait.
#[cfg(feature = "client")]
#[doc(hidden)]
pub struct Remote {
    interface: &'static str,
    target: RemoteTarget,
}

#[cfg(feature = "client")]
enum RemoteTarget {
    /// The endpoint of one remote decision.
    Fixed(crate::dispatch::Endpoint),
    /// A checked route, which decides again at each call.
    Route(ClientRoute),
}

#[cfg(feature = "client")]
impl std::fmt::Debug for Remote {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Remote")
            .field("interface", &self.interface)
            .finish_non_exhaustive()
    }
}

#[cfg(feature = "client")]
impl Remote {
    /// A wire client over a checked route, for the route's interface.
    pub(crate) fn over(route: ClientRoute) -> Self {
        Self {
            interface: route.interface,
            target: RemoteTarget::Route(route),
        }
    }

    fn with_endpoint<R>(
        &self,
        f: impl FnOnce(&crate::dispatch::Endpoint) -> R,
    ) -> Result<R, RpcError> {
        match &self.target {
            RemoteTarget::Fixed(endpoint) => Ok(f(endpoint)),
            RemoteTarget::Route(route) => {
                let decision = route.decide().map_err(ClientRoute::refused)?;
                let endpoint = route.endpoint(&decision.callee).ok_or_else(|| {
                    RpcError::from(RpcTransportError::new(
                        0,
                        "",
                        format!(
                            "{} is served in this process now; its wire client calls a remote callee only",
                            route.interface
                        ),
                    ))
                })?;
                Ok(f(&endpoint))
            }
        }
    }

    /// Send one call of `method` to the bound interface and wait for its
    /// result. Generated code only. A remote error comes with its details'
    /// text, for a declared error's typed details.
    pub fn dispatch_sync(
        &self,
        method: &str,
        args: &serde_json::Map<String, serde_json::Value>,
    ) -> Result<Box<serde_json::value::RawValue>, crate::errors::CallFailure> {
        self.with_endpoint(|e| e.dispatch_sync(self.interface, method, args))?
    }

    /// Send one call of `method` to the bound interface. Generated code only.
    pub async fn dispatch_async(
        &self,
        method: &str,
        args: &serde_json::Map<String, serde_json::Value>,
    ) -> Result<Box<serde_json::value::RawValue>, crate::errors::CallFailure> {
        let endpoint = match &self.target {
            RemoteTarget::Fixed(endpoint) => {
                return endpoint.dispatch_async(self.interface, method, args).await;
            }
            RemoteTarget::Route(_) => self.with_endpoint(crate::dispatch::Endpoint::clone)?,
        };
        endpoint.dispatch_async(self.interface, method, args).await
    }
}

// ---------------------------------------------------------------------------
// Serving: the boot checks
// ---------------------------------------------------------------------------

/// An explicit body limit, which must be positive: it is never coerced.
#[cfg(feature = "server")]
pub(crate) fn positive_body_limit(limit: u64) -> u64 {
    assert!(limit > 0, "max_body_bytes must be positive; got {limit}");
    limit
}

/// Print the one refusal line and exit with status 2.
#[cfg(feature = "server")]
pub(crate) fn refuse_and_exit(refusal: &Refusal) -> ! {
    eprintln!("{}", refusal.line());
    std::process::exit(2)
}

#[cfg(feature = "server")]
pub(crate) use serving::{ServingPlan, prepare, run_or_serve_compat};
#[cfg(feature = "server")]
pub use serving::{Runner, Serve, ServingHandle, run};

#[cfg(feature = "server")]
mod serving {
    use std::fmt;
    use std::future::Future;
    use std::panic::AssertUnwindSafe;
    use std::pin::Pin;
    use std::sync::Arc;
    use std::time::Duration;

    use tokio::sync::watch;

    use super::{ServingOwner, refuse_and_exit, setting, settings};
    use crate::resolve::{
        self, AuthMode as ResolvedAuth, Explicit, Inputs, Phase, Refusal, RefusalCode, RoleKind,
        Runtime, SHARED_SECRET, ServeArgs, Snapshot,
    };
    use crate::server::{AuthMode, RpcRouter, ServerHandle, ServerState, StateConfig};

    /// How long a stopping listener waits for its open connections after the
    /// last call has finished, beyond the bounded discard of an unread body.
    const SHUTDOWN_GRACE: Duration = Duration::from_secs(3);

    /// The serving checks passed: the snapshot, and the wire state it serves.
    pub(crate) struct ServingPlan {
        pub(crate) snapshot: Snapshot,
        pub(crate) state: Option<Arc<ServerState>>,
    }

    fn server_factory(name: &str) -> Option<&'static crate::HttpServerFactory> {
        inventory::iter::<crate::HttpServerFactory>
            .into_iter()
            .find(|f| f.interface_name == name)
    }

    fn splits_reachable(name: &str) -> bool {
        #[cfg(feature = "client")]
        {
            inventory::iter::<crate::HttpAdapterFactory>
                .into_iter()
                .any(|f| f.interface_name == name)
        }
        #[cfg(not(feature = "client"))]
        {
            let _ = name;
            false
        }
    }

    /// Resolve the serving phase and run the boot checks.
    ///
    /// This is the one serving path: the standalone listener, a mount and the
    /// function adapter all build their wire state here, from the snapshot.
    /// The served routes look up their provider in the process registry at
    /// each call, as a client does; `no-provider` is still checked now.
    /// `owned` makes the returned state an owner of what it serves for as long
    /// as it lives.
    pub(crate) fn prepare(
        runtime: Runtime,
        serve: Option<ServeArgs>,
        ready: bool,
        owned: bool,
    ) -> Result<ServingPlan, Refusal> {
        let registrations = super::registrations();
        let explicit = Explicit {
            clients: Default::default(),
            serve,
        };
        let snapshot = resolve::resolve(Inputs {
            settings: settings(),
            runtime,
            phase: &Phase::Serve,
            registrations: &registrations,
            explicit: &explicit,
        })?;

        // 14. Type binding: every served wagon needs its generated server
        // adapter, and every wagon the snapshot splits its client adapter.
        let mut unsupported: Vec<String> = snapshot
            .served
            .iter()
            .filter(|n| server_factory(n).is_none())
            .cloned()
            .collect();
        unsupported.extend(
            snapshot
                .callees
                .iter()
                .filter(|(n, c)| c.is_remote() && !splits_reachable(n))
                .map(|(n, _)| n.clone()),
        );
        if !unsupported.is_empty() {
            return Err(Refusal::new(RefusalCode::TypeUnsupported, unsupported));
        }

        if snapshot.served.is_empty() {
            return Ok(ServingPlan {
                snapshot,
                state: None,
            });
        }
        let auth = snapshot
            .auth
            .clone()
            .unwrap_or_else(|| unreachable!("a serving snapshot has its auth"));
        let limit = snapshot
            .max_body_bytes
            .clone()
            .unwrap_or_else(|| unreachable!("a serving snapshot has its body limit"));
        let mut router: Option<RpcRouter> = None;
        for name in &snapshot.served {
            let factory = server_factory(name)
                .unwrap_or_else(|| unreachable!("type binding checked every served wagon"));
            // No provider is bound here: a route looks up the provider
            // registered for its interface at each call.
            let mut r = (factory.build_router)(crate::__macro_support::Sealed(()));
            if let Some(source) = auth.served.get(name)
                && source != SHARED_SECRET
                && let Some(token) = setting(source)
            {
                r = r.with_token(token);
            }
            router = Some(match router {
                None => r,
                Some(acc) => acc.merge(r),
            });
        }
        let mode = match auth.mode {
            ResolvedAuth::Bearer => AuthMode::Bearer,
            ResolvedAuth::None => AuthMode::None,
            ResolvedAuth::Provider => AuthMode::Provider,
        };
        // The shared secret is the server's fallback (Wire 2 Step 2) only when
        // some served interface selects it: one that every served interface's
        // own token shadows is not read, so it is never checked either.
        let shared_token = (mode == AuthMode::Bearer
            && auth.served.values().any(|source| source == SHARED_SECRET))
        .then(|| setting(SHARED_SECRET).map(str::to_string))
        .flatten();
        let owner = owned.then(|| ServingOwner::acquire(&snapshot.served));
        let state = router
            .unwrap_or_else(|| unreachable!("something is served"))
            .into_state(StateConfig {
                auth_mode: mode,
                shared_token,
                max_body_bytes: usize::try_from(limit.value).unwrap_or(usize::MAX),
                ready,
                owner,
            });
        Ok(ServingPlan {
            snapshot,
            state: Some(state),
        })
    }

    /// `run_or_serve`'s compatibility rule, and only its: an application
    /// written before the start-up contract served its `peer-<I>` role through
    /// the function platform's runtime when `AWS_LAMBDA_RUNTIME_API` was set.
    /// A `serve:` role (of which `peer-<I>` is an alias) keeps that; any other
    /// role takes the process path, so `main+serve:` still runs `main`. [`run`]
    /// itself never chooses the function runtime from the environment: the
    /// runtime kind is `function` only when the process enters through the
    /// function adapter (`wire/startup-v2.md` §4).
    pub(crate) async fn run_or_serve_compat<F, Fut, T, E>(main: F) -> Result<T, E>
    where
        F: FnOnce() -> Fut,
        Fut: Future<Output = Result<T, E>>,
        E: fmt::Display,
    {
        let serve_only = resolve::parse_role(setting(resolve::ROLE))
            .is_some_and(|role| role.kind == RoleKind::Serve);
        let runtime = if serve_only && setting("AWS_LAMBDA_RUNTIME_API").is_some() {
            Runtime::Function
        } else {
            Runtime::Process
        };
        Runner::new().run_as(runtime, main).await
    }

    // -----------------------------------------------------------------------
    // Standalone listener
    // -----------------------------------------------------------------------

    struct Shared {
        host: String,
        port: u16,
        stop: watch::Sender<bool>,
        lifecycle: ServerHandle,
    }

    impl Shared {
        /// Begin the drain: health and new authenticated calls answer `503`.
        fn request_stop(&self) {
            self.lifecycle.set_draining(true);
            self.stop.send_replace(true);
        }
    }

    /// What a before-ready hook receives: the bound address and the drain.
    #[derive(Clone)]
    pub struct ServingHandle {
        shared: Arc<Shared>,
    }

    impl fmt::Debug for ServingHandle {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("ServingHandle")
                .field("host", &self.shared.host)
                .field("port", &self.shared.port)
                .finish_non_exhaustive()
        }
    }

    impl ServingHandle {
        /// The bound host (as the settings wrote it) and port.
        pub fn address(&self) -> (String, u16) {
            (self.shared.host.clone(), self.shared.port)
        }

        /// The bound port.
        pub fn port(&self) -> u16 {
            self.shared.port
        }

        /// Whether the drain has begun.
        pub fn stopping(&self) -> bool {
            *self.shared.stop.borrow()
        }

        /// Begin the drain, as a stop signal would.
        pub fn drain(&self) {
            self.shared.request_stop();
        }
    }

    type BeforeReady =
        Box<dyn FnOnce(ServingHandle) -> Pin<Box<dyn Future<Output = ()> + Send>> + Send>;

    fn boxed_hook<F, Fut>(hook: F) -> BeforeReady
    where
        F: FnOnce(ServingHandle) -> Fut + Send + 'static,
        Fut: Future<Output = ()> + Send + 'static,
    {
        Box::new(move |handle| Box::pin(hook(handle)))
    }

    async fn stopped(stop: &watch::Sender<bool>) {
        let mut rx = stop.subscribe();
        let _ = rx.wait_for(|stopping| *stopping).await;
    }

    /// Count delivered stop signals apart from the drain: the first begins the
    /// drain (even one that `main` returning already began), the second exits
    /// at once with `128 + n`.
    #[cfg(unix)]
    fn watch_stop_signals(shared: Arc<Shared>) -> std::io::Result<tokio::task::JoinHandle<()>> {
        use tokio::signal::unix::{SignalKind, signal};
        let mut term = signal(SignalKind::terminate())?;
        let mut int = signal(SignalKind::interrupt())?;
        Ok(tokio::spawn(async move {
            let mut delivered = 0u32;
            loop {
                let number = tokio::select! {
                    Some(()) = term.recv() => 15,
                    Some(()) = int.recv() => 2,
                    else => return,
                };
                delivered += 1;
                if delivered > 1 {
                    std::process::exit(128 + number);
                }
                shared.request_stop();
            }
        }))
    }

    #[cfg(not(unix))]
    fn watch_stop_signals(shared: Arc<Shared>) -> std::io::Result<tokio::task::JoinHandle<()>> {
        Ok(tokio::spawn(async move {
            let mut delivered = 0u32;
            while tokio::signal::ctrl_c().await.is_ok() {
                delivered += 1;
                if delivered > 1 {
                    std::process::exit(128 + 2);
                }
                shared.request_stop();
            }
        }))
    }

    /// The SDK-owned listener: port, signals and drain. Returns the exit status.
    async fn run_standalone<M: Future<Output = i32>>(
        plan: ServingPlan,
        main: Option<M>,
        before_ready: Option<BeforeReady>,
    ) -> std::io::Result<i32> {
        let ServingPlan { snapshot, state } = plan;
        let state = state.unwrap_or_else(|| unreachable!("something is served"));
        let bind = snapshot
            .bind
            .clone()
            .unwrap_or_else(|| unreachable!("a standalone listener binds"));
        let host = bind.host.trim_start_matches('[').trim_end_matches(']');
        let listener = tokio::net::TcpListener::bind((host, bind.port)).await?;
        let port = listener.local_addr()?.port();
        let (stop, _) = watch::channel(false);
        let shared = Arc::new(Shared {
            host: bind.host.clone(),
            port,
            stop,
            lifecycle: state.handle(),
        });
        let handle = ServingHandle {
            shared: Arc::clone(&shared),
        };
        let signals = watch_stop_signals(Arc::clone(&shared))?;
        let owner = ServingOwner::acquire(&snapshot.served);

        let (shutdown_tx, shutdown_rx) = tokio::sync::oneshot::channel::<()>();
        let router = crate::server::standalone_router(Arc::clone(&state));
        let mut server = tokio::spawn(async move {
            axum::serve(listener, router)
                .with_graceful_shutdown(async move {
                    let _ = shutdown_rx.await;
                })
                .await
        });

        if let Some(hook) = before_ready {
            tokio::select! {
                biased;
                _ = stopped(&shared.stop) => {}
                _ = hook(handle.clone()) => {}
            }
        }
        if !handle.stopping() {
            shared.lifecycle.set_ready(true);
        }
        let status = match main {
            // A stop signal interrupts main: its future is dropped.
            Some(main) => {
                tokio::pin!(main);
                tokio::select! {
                    biased;
                    _ = stopped(&shared.stop) => 0,
                    status = &mut main => status,
                }
            }
            None => {
                stopped(&shared.stop).await;
                0
            }
        };
        // main returning begins the drain too; that is not a delivered signal.
        shared.request_stop();
        state.wait_idle().await;
        let _ = shutdown_tx.send(());
        let bound = crate::server::DISCARD_MAX_TIME + SHUTDOWN_GRACE;
        if tokio::time::timeout(bound, &mut server).await.is_err() {
            server.abort();
        }
        signals.abort();
        drop(owner);
        Ok(status)
    }

    /// `main`'s exit status: `0` when it returns `Ok`, `1` when it returns an
    /// error (printed to standard error) or panics, whether the panic comes
    /// while `main` builds its future or while that future is polled.
    async fn main_status<F, Fut, T, E>(main: F) -> i32
    where
        F: FnOnce() -> Fut,
        Fut: Future<Output = Result<T, E>>,
        E: fmt::Display,
    {
        let future = match std::panic::catch_unwind(AssertUnwindSafe(main)) {
            Ok(future) => future,
            Err(_) => return 1,
        };
        match CatchUnwind(Box::pin(future)).await {
            Ok(Ok(_)) => 0,
            Ok(Err(e)) => {
                eprintln!("caravan-rpc: main failed: {e}");
                1
            }
            Err(_) => 1,
        }
    }

    struct CatchUnwind<F>(Pin<Box<F>>);

    impl<F: Future> Future for CatchUnwind<F> {
        type Output = std::thread::Result<F::Output>;

        fn poll(
            mut self: Pin<&mut Self>,
            cx: &mut std::task::Context<'_>,
        ) -> std::task::Poll<Self::Output> {
            match std::panic::catch_unwind(AssertUnwindSafe(|| self.0.as_mut().poll(cx))) {
                Ok(std::task::Poll::Pending) => std::task::Poll::Pending,
                Ok(std::task::Poll::Ready(v)) => std::task::Poll::Ready(Ok(v)),
                Err(payload) => std::task::Poll::Ready(Err(payload)),
            }
        }
    }

    // -----------------------------------------------------------------------
    // Entry points
    // -----------------------------------------------------------------------

    /// Run `main`, serve, or both, as `CARAVAN_RPC_ROLE` says.
    ///
    /// * No role: run `main` and return what it returns.
    /// * `serve:A[,B]` (`peer-A` is read as `serve:A`): serve and never run
    ///   `main`; exit `0` after the drain a stop signal begins.
    /// * `main+serve:A[,B]`: serve on `CARAVAN_RPC_BIND_ADDR` beside `main`;
    ///   when `main` returns `Ok`, drain and exit `0`; when it returns an error
    ///   or panics, drain and exit `1`. A stop signal begins the drain and ends
    ///   `main` (its future is dropped), then exits `0` once drained.
    ///
    /// A refusal prints the refusal line and exits `2` before any socket
    /// opens. `run` is a process entry whatever the environment says: to serve
    /// as a function, enter through [`crate::function::FunctionAdapter`].
    pub async fn run<F, Fut, T, E>(main: F) -> Result<T, E>
    where
        F: FnOnce() -> Fut,
        Fut: Future<Output = Result<T, E>>,
        E: fmt::Display,
    {
        Runner::new().run(main).await
    }

    /// [`run`] with a hook that runs after the socket is bound and before the
    /// server reports ready.
    #[derive(Default)]
    pub struct Runner {
        before_ready: Option<BeforeReady>,
    }

    impl fmt::Debug for Runner {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("Runner").finish_non_exhaustive()
        }
    }

    impl Runner {
        pub fn new() -> Self {
            Self::default()
        }

        /// Run `hook` after the socket is bound and before ready. A stop signal
        /// during the hook ends it and begins the drain.
        pub fn before_ready<F, Fut>(mut self, hook: F) -> Self
        where
            F: FnOnce(ServingHandle) -> Fut + Send + 'static,
            Fut: Future<Output = ()> + Send + 'static,
        {
            self.before_ready = Some(boxed_hook(hook));
            self
        }

        /// See [`run`].
        pub async fn run<F, Fut, T, E>(self, main: F) -> Result<T, E>
        where
            F: FnOnce() -> Fut,
            Fut: Future<Output = Result<T, E>>,
            E: fmt::Display,
        {
            self.run_as(Runtime::Process, main).await
        }

        /// [`Runner::run`] under the given runtime kind.
        async fn run_as<F, Fut, T, E>(self, runtime: Runtime, main: F) -> Result<T, E>
        where
            F: FnOnce() -> Fut,
            Fut: Future<Output = Result<T, E>>,
            E: fmt::Display,
        {
            // An executable compiled in an export build neither serves nor
            // runs `main` here: this stop comes before any refusal is
            // evaluated, and its status is `1`, never the refusal's `2`.
            if let Some(line) = super::export_build_serve_line() {
                eprintln!("{line}");
                std::process::exit(1);
            }
            let plan = match prepare(runtime, None, false, false) {
                Ok(plan) => plan,
                Err(refusal) => refuse_and_exit(&refusal),
            };
            if plan.snapshot.served.is_empty() {
                return main().await;
            }
            if runtime == Runtime::Function {
                std::process::exit(crate::function::serve_plan(plan).await);
            }
            let with_main = (plan.snapshot.role.kind == RoleKind::MainServe).then(|| main_status(main));
            match run_standalone(plan, with_main, self.before_ready).await {
                Ok(status) => std::process::exit(status),
                Err(e) => {
                    eprintln!("caravan-rpc: cannot serve: {e}");
                    std::process::exit(1)
                }
            }
        }
    }

    /// Serve interfaces in code, standalone.
    ///
    /// Binds the explicit port if given, else `PORT`, else
    /// `CARAVAN_RPC_BIND_ADDR`, else `0.0.0.0:8080`, and returns after the
    /// drain a stop signal (or [`ServingHandle::drain`]) begins. Naming no
    /// interface serves the role's. A refusal prints the refusal line and exits
    /// `2` before any socket opens.
    #[derive(Default)]
    pub struct Serve {
        interfaces: Vec<String>,
        port: Option<u16>,
        host: Option<String>,
        max_body_bytes: Option<u64>,
        before_ready: Option<BeforeReady>,
    }

    impl fmt::Debug for Serve {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("Serve")
                .field("interfaces", &self.interfaces)
                .field("port", &self.port)
                .field("host", &self.host)
                .field("max_body_bytes", &self.max_body_bytes)
                .finish_non_exhaustive()
        }
    }

    impl Serve {
        pub fn new() -> Self {
            Self::default()
        }

        /// Serve the `#[wagon]` trait `T`, an interface this code declares
        /// ([`crate::Servable`]): a generated caller cannot be served.
        ///
        /// # Panics
        ///
        /// If `T` is not a `#[wagon]` trait object type; `Servable`
        /// admits no other.
        pub fn interface<T: ?Sized + crate::Servable + 'static>(mut self) -> Self {
            let name = crate::wagon_name::<T>().unwrap_or_else(|| {
                panic!("{} is not a #[wagon] trait", std::any::type_name::<T>())
            });
            self.interfaces.push(name.to_string());
            self
        }

        /// Listen on this port, whatever `PORT` and `CARAVAN_RPC_BIND_ADDR`
        /// say (they are still validated). `0` lets the system choose.
        pub fn port(mut self, port: u16) -> Self {
            self.port = Some(port);
            self
        }

        /// Listen on this host; the port still follows the bind order.
        pub fn host(mut self, host: impl Into<String>) -> Self {
            self.host = Some(host.into());
            self
        }

        /// The request body limit, instead of `CARAVAN_RPC_MAX_BODY_BYTES`.
        ///
        /// # Panics
        ///
        /// If `limit` is `0`: a body limit must be positive.
        pub fn max_body_bytes(mut self, limit: u64) -> Self {
            self.max_body_bytes = Some(super::positive_body_limit(limit));
            self
        }

        /// Run `hook` after the socket is bound and before ready.
        pub fn before_ready<F, Fut>(mut self, hook: F) -> Self
        where
            F: FnOnce(ServingHandle) -> Fut + Send + 'static,
            Fut: Future<Output = ()> + Send + 'static,
        {
            self.before_ready = Some(boxed_hook(hook));
            self
        }

        /// Serve until drained. An error is a failure to bind the socket.
        pub async fn run(self) -> std::io::Result<()> {
            // An executable compiled in an export build does not serve: an
            // error before any socket opens, not a refusal.
            if let Some(line) = super::export_build_serve_line() {
                return Err(std::io::Error::other(line));
            }
            let args = ServeArgs {
                mounted: false,
                interfaces: self.interfaces,
                port: self.port,
                host: self.host,
                max_body_bytes: self.max_body_bytes,
            };
            let plan = match prepare(Runtime::Process, Some(args), false, false) {
                Ok(plan) => plan,
                Err(refusal) => refuse_and_exit(&refusal),
            };
            let status =
                run_standalone(plan, None::<std::future::Ready<i32>>, self.before_ready).await?;
            if status != 0 {
                std::process::exit(status);
            }
            Ok(())
        }
    }
}

/// The crate-private types that hold a credential: a client's route (its
/// explicit options), its transport and the endpoint it calls. Their `Debug`
/// output never shows the value (`tests/redaction.rs` pins the public ones).
#[cfg(all(test, feature = "client"))]
mod redaction_tests {
    use super::{ClientRoute, Remote, RemoteTarget};
    use crate::ClientOptions;
    use crate::dispatch::{DispatchOptions, Endpoint};

    #[test]
    fn no_debug_output_shows_a_credential() {
        let options = ClientOptions::new().token("marker-argument");
        let endpoint = Endpoint {
            peer: crate::PeerEntry::Http {
                url: "http://127.0.0.1:9".into(),
            },
            options: DispatchOptions {
                token: Some("marker-endpoint".into()),
                timeout: None,
            },
        };
        let route = ClientRoute {
            interface: "Alpha",
            options: options.clone(),
            decision: std::sync::Mutex::new(None),
        };
        let fixed = Remote {
            interface: "Alpha",
            target: RemoteTarget::Fixed(endpoint.clone()),
        };
        let over_a_route = Remote {
            interface: "Alpha",
            target: RemoteTarget::Route(ClientRoute {
                interface: "Alpha",
                options,
                decision: std::sync::Mutex::new(None),
            }),
        };
        let outputs = [
            format!("{endpoint:?}"),
            format!("{:?}", endpoint.options),
            format!("{route:?}"),
            format!("{fixed:?}"),
            format!("{over_a_route:?}"),
        ];
        for out in &outputs {
            assert!(!out.contains("marker"), "a credential in a Debug output: {out}");
        }
        assert!(format!("{endpoint:?}").contains("token: Some(<redacted>)"));
    }
}

#[cfg(all(test, feature = "server"))]
mod tests {
    use super::{BuildError, ServingOwner, StartupRefusal, reset_serving_for_tests, serving_now};
    use crate::resolve::RefusalCode;

    #[test]
    fn a_build_error_says_what_its_parts_say() {
        let refusal = StartupRefusal::new(RefusalCode::NoProvider, ["Billing", "Alpha"]);
        let refused = BuildError::from(refusal.clone());
        assert_eq!(refused.to_string(), "caravan-rpc: refused: no-provider: Alpha,Billing");
        assert_eq!(refused.to_string(), refusal.line());
        assert_eq!(refused.refusal(), Some(&refusal));
        assert_eq!(refused, BuildError::Refused(refusal));

        let export = BuildError::ExportBuild { wagon: "Billing".to_owned() };
        assert_eq!(
            export.to_string(),
            "caravan-rpc: cannot serve: this executable was built with CARAVAN_EXPORT set (wagon Billing); such a build only writes the interface description; build again without CARAVAN_EXPORT"
        );
        assert_eq!(export.refusal(), None);
        // One error type through `?` into a boxed error, with the same text.
        fn through(error: BuildError) -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
            Err(error)?;
            Ok(())
        }
        assert_eq!(through(export.clone()).unwrap_err().to_string(), export.to_string());
    }

    /// The test binary holds one wagon marked as compiled in an export build
    /// (registered by the dispatch tests), so both builders stop on it, before
    /// any refusal could be evaluated.
    #[cfg(all(feature = "client", feature = "server"))]
    #[test]
    fn both_builders_stop_on_a_marked_wagon_first() {
        let expected = BuildError::ExportBuild {
            wagon: "MarkedForExportUnit".to_owned(),
        };
        assert_eq!(crate::mount::Mount::new().build().unwrap_err(), expected);
        assert_eq!(
            crate::function::FunctionAdapter::new().build().unwrap_err(),
            expected
        );
    }

    /// The one test in this binary that touches the serving state.
    #[test]
    fn a_release_from_before_a_reset_changes_nothing_after_it() {
        let alpha = ["Alpha".to_string()];
        let before = ServingOwner::acquire(&alpha);
        assert_eq!(serving_now().0, Some(alpha.to_vec()));
        reset_serving_for_tests();
        assert_eq!(serving_now().0, None);
        let after = ServingOwner::acquire(&alpha);
        drop(before);
        assert_eq!(serving_now().0, Some(alpha.to_vec()));
        drop(after);
        assert_eq!(serving_now().0, Some(vec![]));
    }
}
