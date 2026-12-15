//! The function adapter: serve `#[wagon]` traits from an AWS Lambda Function
//! URL through `lambda_http`.
//!
//! ```ignore
//! provide::<dyn Billing>(Arc::new(BillingImpl));
//! caravan_rpc::function::FunctionAdapter::new()
//!     .interface::<dyn Billing>()
//!     .run()
//!     .await?;
//! ```
//!
//! Entering through this adapter makes the runtime kind `function` in the
//! start-up contract (`wire/startup-v2.md`): no socket is opened, listen
//! settings are neither read nor validated, and the authentication mode
//! defaults to `provider`.
//!
//! Building a [`FunctionAdapter`], or merely linking this module, reads
//! nothing. [`FunctionAdapter::build`] is the function's cold start: it reads
//! the settings (once, as any other entry would) and runs the serving checks.
//!
//! Ownership: a [`FunctionHandler`] owns the interfaces it serves while it is
//! alive, the handler and every router it handed out; they are local to this
//! process's clients until the last of them is dropped. Each call goes to the
//! provider registered when the call is made.
//!
//! Authentication follows `CARAVAN_RPC_AUTH`:
//!
//! * unset or `provider`: a request is admitted only when the event carries the
//!   platform's caller identity, `requestContext.authorizer.iam`, which AWS sets
//!   only for a Function URL with `AuthType: AWS_IAM`. Without it the request
//!   gets the same `401 unauthenticated` as a bad bearer token, on known and
//!   unknown interfaces alike. Being a function is not authentication: the same
//!   adapter can sit behind a Function URL with `AuthType: NONE`;
//! * `bearer`: a token as on any server (`CARAVAN_RPC_TOKEN_<I>`, then
//!   `CARAVAN_RPC_SHARED_SECRET`), for a function address that does not sign;
//! * `none`: no check.

use std::fmt;
use std::sync::Arc;

use axum::Router;

use crate::resolve::{Runtime, ServeArgs};
use crate::server::{ServerHandle, ServerState};
use crate::startup::{BuildError, ServingPlan, prepare};

/// Which interfaces the function serves; [`FunctionAdapter::build`] runs the
/// serving checks.
#[derive(Debug, Default, Clone)]
pub struct FunctionAdapter {
    interfaces: Vec<String>,
    max_body_bytes: Option<u64>,
}

impl FunctionAdapter {
    /// Serve the role's interfaces unless [`FunctionAdapter::interface`] names
    /// some.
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

    /// The body limit for this handler only, instead of
    /// `CARAVAN_RPC_MAX_BODY_BYTES`.
    ///
    /// # Panics
    ///
    /// If `limit` is `0`: a body limit must be positive.
    pub fn max_body_bytes(mut self, limit: u64) -> Self {
        self.max_body_bytes = Some(crate::startup::positive_body_limit(limit));
        self
    }

    /// The cold start: read the settings if nothing has, run the serving
    /// checks, and build the handler. A refusal is returned as
    /// [`BuildError::Refused`].
    ///
    /// An executable that contains a wagon compiled in an export build (one
    /// that only writes the interface description) returns
    /// [`BuildError::ExportBuild`] before anything is read or built.
    pub fn build(self) -> Result<FunctionHandler, BuildError> {
        BuildError::check_export_build()?;
        let args = ServeArgs {
            mounted: false,
            interfaces: self.interfaces,
            max_body_bytes: self.max_body_bytes,
            ..ServeArgs::default()
        };
        let plan = prepare(Runtime::Function, Some(args), true, true)?;
        Ok(FunctionHandler::from_plan(plan))
    }

    /// Build the handler and serve it with `lambda_http`. A refusal prints the
    /// refusal line and exits `2`. An executable compiled in an export build
    /// accepts no event: [`FunctionAdapter::build`]'s export-build error is
    /// returned, not a refusal.
    pub async fn run(self) -> Result<(), lambda_http::Error> {
        let handler = match self.build() {
            Ok(h) => h,
            Err(BuildError::Refused(refusal)) => crate::startup::refuse_and_exit(&refusal),
            Err(other) => return Err(other.into()),
        };
        lambda_http::run(handler.router()).await
    }
}

/// A built function handler: its router and its ready/draining handle.
#[derive(Clone)]
pub struct FunctionHandler {
    served: Vec<String>,
    state: Arc<ServerState>,
}

impl fmt::Debug for FunctionHandler {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("FunctionHandler")
            .field("served", &self.served)
            .finish_non_exhaustive()
    }
}

impl FunctionHandler {
    fn from_plan(plan: ServingPlan) -> Self {
        let state = plan
            .state
            .unwrap_or_else(|| unreachable!("a function adapter serves its interface"));
        Self {
            served: plan.snapshot.served,
            state,
        }
    }

    /// The interfaces this handler serves.
    pub fn served(&self) -> &[String] {
        &self.served
    }

    /// The router to hand to `lambda_http::run`: every path goes to the wire
    /// core. It keeps the handler's ownership alive while it lives.
    pub fn router(&self) -> Router {
        crate::server::standalone_router(Arc::clone(&self.state))
    }

    /// The ready/draining handle. Holding it does not keep the handler alive.
    pub fn handle(&self) -> ServerHandle {
        self.state.handle()
    }
}

/// Serve a plan the runtime resolved under the function runtime kind
/// (`run_or_serve`'s compatibility rule: a `serve:` or `peer-<I>` role on a
/// function platform). Returns the exit status.
pub(crate) async fn serve_plan(plan: ServingPlan) -> i32 {
    let handler = FunctionHandler::from_plan(plan);
    handler.handle().set_ready(true);
    let _owner = crate::startup::ServingOwner::acquire(&handler.served);
    match lambda_http::run(handler.router()).await {
        Ok(()) => 0,
        Err(e) => {
            eprintln!("caravan-rpc: function runtime failed: {e}");
            1
        }
    }
}
