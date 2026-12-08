// A type macro whose rule matches the literal input `self::Amount`, written
// in a `#[wagon]` trait's signatures, receives that input unchanged: the macro
// emits the tokens the user wrote as they are, in the declaring module. The
// case makes real calls over the wire.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, client_with, provide};

pub mod billing {
    use caravan_rpc::{RpcError, wagon};

    pub type Amount = i64;

    macro_rules! wire_type {
        (self::Amount) => {
            self::Amount
        };
    }

    #[wagon]
    pub trait Ledger: Send + Sync {
        fn charge(
            &self,
            amount: wire_type!(self::Amount),
            #[default = 0] tip: wire_type!(self::Amount),
        ) -> Result<wire_type!(self::Amount), RpcError>;
    }

    pub struct Books;

    impl Ledger for Books {
        fn charge(&self, amount: Amount, tip: Amount) -> Result<Amount, RpcError> {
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
    let charged: billing::Amount = wire.charge_call(500).tip(25).send().expect("a call builder");
    assert_eq!(charged, 525);
    assert_eq!(wire.charge(500, 0).expect("a trait method"), 500);

    let ledger = client_with::<dyn billing::Ledger>(ClientOptions::new().url(&base))
        .expect("the client");
    assert_eq!(ledger.charge(1, 2).expect("a remote call"), 3);
}
