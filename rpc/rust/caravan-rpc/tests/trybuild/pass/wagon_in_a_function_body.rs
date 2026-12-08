// A `#[wagon]` trait declared inside a function body, with a different trait
// of the same name in the enclosing module: everything the macro generates
// that names the trait stays where the trait is declared, so it is the
// function-local trait, and a remote call reaches the function-local provider.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, client_with, provide, wagon};

/// Not a wagon: a plain trait with the same name and the same method.
#[allow(dead_code)]
pub trait Ledger: Send + Sync {
    fn balance(&self, floor: i64) -> Result<i64, RpcError>;
}

fn main() {
    #[wagon]
    trait Ledger: Send + Sync {
        fn balance(&self, #[default = 0] floor: i64) -> Result<i64, RpcError>;
    }

    struct Books;

    impl Ledger for Books {
        fn balance(&self, floor: i64) -> Result<i64, RpcError> {
            Ok(42.max(floor))
        }
    }

    provide::<dyn Ledger>(Arc::new(Books));
    let base = loopback::serve::<dyn Ledger>();

    // The trait object: its remote adapter is the function-local trait's.
    let ledger = client_with::<dyn Ledger>(ClientOptions::new().url(&base)).expect("the client");
    assert_eq!(ledger.balance(0).expect("a remote call"), 42);

    // The wire client and its call builder.
    let wire = client_with::<LedgerHttpClient>(ClientOptions::new().url(&base))
        .expect("the wire client");
    assert_eq!(wire.balance_call().floor(50).send().expect("a call builder"), 50);
    assert_eq!(wire.balance(7).expect("a trait method"), 42);
}
