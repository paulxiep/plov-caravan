// A type macro that expands to a `super::` path, written in a `#[wagon]`
// trait's signatures, names the same type in everything the macro generates:
// every generated item that names a user type stays in the declaring module.
// The case makes real calls over the wire.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, client_with, provide};

pub mod domain {
    pub type Amount = i64;
}

pub mod billing {
    use caravan_rpc::{RpcError, wagon};

    macro_rules! amount {
        () => {
            super::domain::Amount
        };
    }

    #[wagon]
    pub trait Ledger: Send + Sync {
        fn charge(
            &self,
            amount: amount!(),
            #[default = 0] tip: amount!(),
        ) -> Result<amount!(), RpcError>;
    }

    pub struct Books;

    impl Ledger for Books {
        fn charge(&self, amount: amount!(), tip: amount!()) -> Result<amount!(), RpcError> {
            Ok(amount + tip)
        }
    }
}

fn main() {
    use billing::Ledger as _;

    provide::<dyn billing::Ledger>(Arc::new(billing::Books));
    let base = loopback::serve::<dyn billing::Ledger>();

    let wire = client_with::<billing::LedgerHttpClient>(ClientOptions::new().url(&base))
        .expect("the wire client");
    let charged: domain::Amount = wire.charge_call(500).tip(25).send().expect("a call builder");
    assert_eq!(charged, 525);
    assert_eq!(wire.charge(500, 0).expect("a trait method"), 500);

    let ledger = client_with::<dyn billing::Ledger>(ClientOptions::new().url(&base))
        .expect("the client");
    assert_eq!(ledger.charge(1, 2).expect("a remote call"), 3);
}
