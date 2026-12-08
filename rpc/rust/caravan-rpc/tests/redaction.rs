//! A credential's value never appears in a default `Debug` output
//! (`wire/startup-v2.md` §7.4).
//!
//! Every credential source holds a synthetic marker: a per-interface token,
//! the shared secret, the setting a `tokenSetting` names, and the explicit
//! `token` argument. The `Debug` output of every type that holds one says at
//! most whether it is set. The crate-private types (a client's route, its
//! transport and endpoint) are pinned by `startup::redaction_tests`.

#![cfg(feature = "client")]

#[macro_use]
mod support;

use std::collections::BTreeMap;

use caravan_rpc::resolve::{self, ClientArgs, Explicit, Inputs, Phase, Runtime};
use caravan_rpc::startup;
use caravan_rpc::{ClientOptions, RpcError, client_with, wagon};

const MARKER: &str = "marker";

#[wagon]
pub trait Alpha: Send + Sync {
    fn ping(&self) -> Result<i64, RpcError>;
}

#[test]
fn no_debug_output_shows_a_credential() {
    in_child!(
        "no_debug_output_shows_a_credential",
        &[
            (
                "CARAVAN_RPC_PEERS",
                r#"{"Alpha": {"mode": "http", "url": "http://127.0.0.1:9", "tokenSetting": "ALPHA_KEY"}}"#,
            ),
            ("ALPHA_KEY", "marker-token-setting"),
            ("CARAVAN_RPC_TOKEN_ALPHA", "marker-per-interface"),
            ("CARAVAN_RPC_SHARED_SECRET", "marker-shared"),
        ],
        async { check() }
    )
}

fn check() {
    // The settings snapshot holds every marker that comes from a setting.
    let settings = startup::settings();
    assert_eq!(settings.get("ALPHA_KEY").map(String::as_str), Some("marker-token-setting"));
    assert_eq!(
        settings.get("CARAVAN_RPC_SHARED_SECRET").map(String::as_str),
        Some("marker-shared")
    );

    let options = ClientOptions::new()
        .url("http://127.0.0.1:9")
        .token("marker-argument");
    let args = ClientArgs {
        url: Some("http://127.0.0.1:9".into()),
        token: Some("marker-argument".into()),
        timeout_ms: None,
    };
    let explicit = Explicit {
        clients: BTreeMap::from([("Alpha".to_string(), args.clone())]),
        serve: None,
    };
    let registrations = startup::registrations();
    let phase = Phase::Client { serving: None };
    let inputs = Inputs {
        settings,
        runtime: Runtime::Process,
        phase: &phase,
        registrations: &registrations,
        explicit: &explicit,
    };
    let resolved = resolve::resolve(inputs);
    // Both clients are built: the caller checks accept every credential.
    client_with::<dyn Alpha>(options.clone()).expect("a client with the argument");
    client_with::<dyn Alpha>(ClientOptions::new()).expect("a client with the setting");

    let outputs = [
        format!("{settings:?}"),
        format!("{settings:#?}"),
        format!("{options:?}"),
        format!("{args:?}"),
        format!("{explicit:?}"),
        format!("{inputs:?}"),
        format!("{resolved:?}"),
    ];
    for out in &outputs {
        assert!(!out.contains(MARKER), "a credential in a Debug output: {out}");
    }

    // Whether a token is set is still shown.
    assert!(format!("{options:?}").contains("token: Some(<redacted>)"));
    assert!(format!("{args:?}").contains("token: Some(<redacted>)"));
    assert!(format!("{:?}", ClientOptions::new()).contains("token: None"));
    assert!(format!("{settings:?}").contains("\"ALPHA_KEY\": <redacted>"));
}
