// Generic helpers over `provide` and over the serving types name the bound
// `Servable`: `T: ?Sized + Servable + Send + Sync + 'static` for `provide`,
// `T: ?Sized + Servable + 'static` for `Serve`, `Mount` and `FunctionAdapter`.
use std::sync::Arc;

use caravan_rpc::function::FunctionAdapter;
use caravan_rpc::mount::Mount;
use caravan_rpc::{RpcError, Serve, Servable, provide, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, RpcError>;
}

mod published {
    caravan_rpc::include_interface!("../../generate/calls.interface.json");
}

struct Fixed;

impl Ledger for Fixed {
    fn balance(&self) -> Result<i64, RpcError> {
        Ok(1)
    }
}

fn register<T: ?Sized + Servable + Send + Sync + 'static>(provider: Arc<T>) {
    provide::<T>(provider);
}

fn serving<T: ?Sized + Servable + 'static>() -> (Serve, Mount, FunctionAdapter) {
    (
        Serve::new().interface::<T>(),
        Mount::new().interface::<T>(),
        FunctionAdapter::new().interface::<T>(),
    )
}

fn main() {
    register::<dyn Ledger>(Arc::new(Fixed));
    let _ = serving::<dyn Ledger>();
    let _ = serving::<dyn published::Calls>();
}
