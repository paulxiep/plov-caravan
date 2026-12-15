// A generated caller can only call: it cannot be provided, served, mounted or
// served by the function adapter.
use std::sync::Arc;

use caravan_rpc::function::FunctionAdapter;
use caravan_rpc::mount::Mount;
use caravan_rpc::{RpcError, Serve, provide};

mod billing {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", caller,);
}

use billing::Billing;

struct Fake;

#[caravan_rpc::__macro_support::async_trait::async_trait]
impl Billing for Fake {
    async fn charge(&self, amount: i64) -> Result<i64, RpcError> {
        Ok(amount)
    }
}

fn main() {
    provide::<dyn Billing>(Arc::new(Fake));
    let _ = Serve::new().interface::<dyn Billing>();
    let _ = Mount::new().interface::<dyn Billing>();
    let _ = FunctionAdapter::new().interface::<dyn Billing>();
}
