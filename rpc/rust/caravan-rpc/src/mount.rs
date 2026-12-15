//! Mount the Wire 2 routes into an application's own axum router.
//!
//! ```ignore
//! let mounted = caravan_rpc::mount::Mount::new()
//!     .interface::<dyn Billing>()
//!     .build()?;                       // the serving checks; a refusal is returned
//! let app = axum::Router::new()
//!     .route("/", get(home))           // the application's own route
//!     .fallback(not_found)             // and its own fallback
//!     .merge(mounted.routes());
//! let handle = mounted.handle();       // ready / draining, set by the application
//! ```
//!
//! [`Mounted::routes`] adds explicit routes for every `/_caravan/` path
//! (`/_caravan/health`, `/_caravan/rpc/{Interface}/{method}` and the rest),
//! with no fallback of their own, so they merge into, or nest in, a router that
//! keeps its own routes and fallback. Inside [`axum::Router::nest`] the wire
//! routes sit below the nesting path.
//!
//! The application owns the port, its routes and its shutdown: the SDK
//! installs no signal handler and reads no listen setting. Authentication is
//! as on a standalone listener: bearer by default, fail-closed.
//!
//! Ownership: from [`Mount::build`] until the mount is discarded (the
//! [`Mounted`] value and every router holding its routes are dropped), the
//! mounted interfaces are local to this process's clients. Owners are counted:
//! another mount or a listener serving the same interface keeps it local until
//! it stops too. axum has no lifespan protocol, so the mount itself is the one
//! owner for its whole life.
//!
//! Draining: the routes report ready once mounted. The application drains them
//! through [`Mounted::handle`] (`set_draining(true)`: health and new
//! authenticated calls answer `503`), and only the application clears it.

use std::fmt;
use std::sync::Arc;

use axum::Router;

use crate::resolve::{Runtime, ServeArgs};
use crate::server::{ServerHandle, ServerState};
use crate::startup::{BuildError, prepare};

/// Which interfaces to mount; [`Mount::build`] runs the serving checks.
#[derive(Debug, Default, Clone)]
pub struct Mount {
    interfaces: Vec<String>,
}

impl Mount {
    /// Mount the role's interfaces unless [`Mount::interface`] names some.
    pub fn new() -> Self {
        Self::default()
    }

    /// Mount the `#[wagon]` trait `T`, an interface this code declares
    /// ([`crate::Servable`]): a generated caller cannot be mounted.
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

    /// Run the serving checks against the registrations made by now, reading
    /// the settings if nothing has read them yet. A refusal is returned as
    /// [`BuildError::Refused`], not printed: the application owns the process.
    ///
    /// An executable that contains a wagon compiled in an export build (one
    /// that only writes the interface description) returns
    /// [`BuildError::ExportBuild`] before anything is read or prepared.
    pub fn build(self) -> Result<Mounted, BuildError> {
        BuildError::check_export_build()?;
        let args = ServeArgs {
            mounted: true,
            interfaces: self.interfaces,
            ..ServeArgs::default()
        };
        let plan = prepare(Runtime::Process, Some(args), true, true)?;
        let state = plan
            .state
            .unwrap_or_else(|| unreachable!("a mount serves what it names"));
        Ok(Mounted {
            served: plan.snapshot.served,
            state,
        })
    }
}

/// Mounted wire routes and their ready/draining handle.
#[derive(Clone)]
pub struct Mounted {
    served: Vec<String>,
    state: Arc<ServerState>,
}

impl fmt::Debug for Mounted {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Mounted")
            .field("served", &self.served)
            .finish_non_exhaustive()
    }
}

impl Mounted {
    /// The interfaces this mount serves.
    pub fn served(&self) -> &[String] {
        &self.served
    }

    /// Explicit routes for every `/_caravan/` path, for any router state `S`.
    pub fn routes<S>(&self) -> Router<S>
    where
        S: Clone + Send + Sync + 'static,
    {
        crate::server::mounted_routes(Arc::clone(&self.state))
    }

    /// The ready/draining handle. Holding it does not keep the mount alive.
    pub fn handle(&self) -> ServerHandle {
        self.state.handle()
    }
}
