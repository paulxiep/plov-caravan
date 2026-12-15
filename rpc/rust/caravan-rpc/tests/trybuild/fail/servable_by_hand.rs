// A generated caller has one role, given by the macro: no implementation
// written by hand makes it an interface this code may provide or serve.
use std::sync::Arc;

use caravan_rpc::{RpcError, provide};

mod by_bound {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", caller);

    impl caravan_rpc::Servable for dyn Billing {}
}

mod by_role {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", caller);

    impl caravan_rpc::__macro_support::Wagon for dyn Billing {
        type Role = caravan_rpc::__macro_support::Declaration;
    }
}

struct Fake;

#[caravan_rpc::__macro_support::async_trait::async_trait]
impl by_bound::Billing for Fake {
    async fn charge(&self, amount: i64) -> Result<i64, RpcError> {
        Ok(amount)
    }
}

fn main() {
    provide::<dyn by_bound::Billing>(Arc::new(Fake));
}
