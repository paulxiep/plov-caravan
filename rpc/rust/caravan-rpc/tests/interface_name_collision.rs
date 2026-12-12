//! One interface name per executable, as the README states: two described
//! wagons with the same interface name in one executable refuse to build a
//! client (`client_with` returns the refusal) and to serve (the line is
//! printed and the process exits `2`), even for one of them alone. The two
//! traits here are described by one file, so both are the interface `Drift`.
//! Every other test binary holds each interface name once.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use caravan_rpc::{ClientOptions, Serve, client_with};

const REFUSAL: &str = "caravan-rpc: refused: setting-collision: Drift";

mod first {
    use caravan_rpc::{RpcError, WagonError, wagon};

    #[derive(Debug, WagonError)]
    pub enum RelayError {
        Gone { message: String },
        Other(RpcError),
    }

    #[wagon(description = "trybuild/descriptions/drift.interface.json")]
    pub trait Drift: Send + Sync {
        fn count(&self, n: i64) -> Result<i64, RpcError>;
        fn ping(&self) -> Result<(), RpcError>;
        fn relay(&self, from: String, to: String) -> Result<String, RelayError>;
    }
}

mod second {
    use caravan_rpc::{RpcError, WagonError, wagon};

    #[derive(Debug, WagonError)]
    pub enum RelayError {
        Gone { message: String },
        Other(RpcError),
    }

    #[wagon(description = "trybuild/descriptions/drift.interface.json")]
    pub trait Drift: Send + Sync {
        fn count(&self, n: i64) -> Result<i64, RpcError>;
        fn ping(&self) -> Result<(), RpcError>;
        fn relay(&self, from: String, to: String) -> Result<String, RelayError>;
    }
}

#[test]
fn a_client_of_either_is_refused() {
    in_child!(
        "a_client_of_either_is_refused",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            let options = || ClientOptions::new().url("http://127.0.0.1:9");
            let first = client_with::<dyn first::Drift>(options())
                .err()
                .expect("refused");
            assert_eq!(first.to_string(), REFUSAL);
            let second = client_with::<dyn second::Drift>(options())
                .err()
                .expect("refused");
            assert_eq!(second.to_string(), REFUSAL);
        }
    )
}

#[test]
fn serving_either_is_refused() {
    const NAME: &str = "serving_either_is_refused";
    if support::child(NAME) {
        support::runtime()
            .block_on(Serve::new().interface::<dyn first::Drift>().port(0).run())
            .unwrap();
        unreachable!("a refusal exits");
    }
    let out = support::spawn(NAME, &[("CARAVAN_RPC_AUTH", "none")]);
    support::assert_exit(&out, 2);
    assert_eq!(support::refusal_lines(&out), vec![REFUSAL.to_string()]);
}
