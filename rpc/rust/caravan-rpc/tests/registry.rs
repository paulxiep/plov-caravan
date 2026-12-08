//! Integration tests for the `caravan-rpc` inproc registry, dispatch mode
//! selection, `#[wagon(local)]` / `#[wagon(identity)]`, and `WagonMetadata`.

#![allow(dead_code)]

#[cfg(all(feature = "client", feature = "server"))]
#[macro_use]
mod support;

use std::sync::Arc;

use caravan_rpc::{
    ClientError, ClientOptions, RpcError, WagonMetadata, client, client_with, is_provided,
    provide, try_client, wagon, wagon_metadata,
};

#[wagon]
trait Greeter: Send + Sync {
    fn greet(&self, name: String) -> Result<String, RpcError>;
}

struct ShoutGreeter;
impl Greeter for ShoutGreeter {
    fn greet(&self, name: String) -> Result<String, RpcError> {
        Ok(format!("HELLO, {}!", name.to_uppercase()))
    }
}

#[test]
fn provide_then_client_returns_registered_impl() {
    provide::<dyn Greeter>(Arc::new(ShoutGreeter));

    let g = client::<dyn Greeter>();
    assert_eq!(g.greet("world".to_string()).unwrap(), "HELLO, WORLD!");
    assert_eq!(
        wagon_metadata("Greeter"),
        Some(&WagonMetadata {
            interface_name: "Greeter",
            local_only: false,
        })
    );
}

#[wagon]
trait Adder: Send + Sync {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError>;
}

struct PlainAdder;
impl Adder for PlainAdder {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError> {
        Ok(a + b)
    }
}

struct BiasedAdder;
impl Adder for BiasedAdder {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError> {
        Ok(a + b + 100)
    }
}

#[test]
fn re_provide_replaces_prior_impl() {
    provide::<dyn Adder>(Arc::new(PlainAdder));
    let saved = client::<dyn Adder>();
    assert_eq!(saved.add(2, 3).unwrap(), 5);

    // A `#[wagon]` client calls the provider registered when the call is made:
    // a saved client and a new one both reach the replacement.
    provide::<dyn Adder>(Arc::new(BiasedAdder));
    assert_eq!(saved.add(2, 3).unwrap(), 105);
    assert_eq!(client::<dyn Adder>().add(2, 3).unwrap(), 105);
}

#[wagon]
trait NeverRegistered: Send + Sync {
    fn unreachable(&self) -> Result<i32, RpcError>;
}

/// A `#[wagon]` client needs no provider when it is built; a call that stays
/// in process with none registered reports the missing provider.
#[test]
fn client_reports_a_missing_provider_when_called() {
    let c = client::<dyn NeverRegistered>();
    let err = c.unreachable().unwrap_err();
    assert!(err.to_string().contains("no impl registered"), "{err}");
}

#[wagon]
trait OptionalSeam: Send + Sync {
    fn ping(&self) -> Result<String, RpcError>;
}

struct PingImpl;
impl OptionalSeam for PingImpl {
    fn ping(&self) -> Result<String, RpcError> {
        Ok("pong".to_string())
    }
}

#[test]
fn try_client_returns_none_when_no_impl_registered() {
    assert!(try_client::<dyn OptionalSeam>().is_none());
    assert!(!is_provided::<dyn OptionalSeam>());

    provide::<dyn OptionalSeam>(Arc::new(PingImpl));

    assert!(is_provided::<dyn OptionalSeam>());
    let s = try_client::<dyn OptionalSeam>().expect("just registered");
    assert_eq!(s.ping().unwrap(), "pong");
}

// Which callee answers, by the peer table, each in a fresh process with that
// table as its only peer setting. The local provider answers one value and
// the remote callee another, so the answer says which one was called.

#[wagon]
trait InprocSeam: Send + Sync {
    fn value(&self) -> Result<i32, RpcError>;
}

struct InprocImpl;
impl InprocSeam for InprocImpl {
    fn value(&self) -> Result<i32, RpcError> {
        Ok(42)
    }
}

#[wagon]
trait HttpSeam: Send + Sync {
    fn label(&self) -> Result<String, RpcError>;
}

struct HttpSeamLocal;
impl HttpSeam for HttpSeamLocal {
    fn label(&self) -> Result<String, RpcError> {
        Ok("local".to_string())
    }
}

#[wagon]
trait LambdaSeam: Send + Sync {
    fn anything(&self) -> Result<i32, RpcError>;
}

struct LambdaImpl;
impl LambdaSeam for LambdaImpl {
    fn anything(&self) -> Result<i32, RpcError> {
        Ok(7)
    }
}

/// One request a stub callee received: its path and `Authorization` field.
#[cfg(all(feature = "client", feature = "server"))]
type Seen = Arc<std::sync::Mutex<Vec<(String, String)>>>;

/// A stub callee on a free port that answers every call with `result` and
/// records what it received; it runs on `rt` until the test ends.
#[cfg(all(feature = "client", feature = "server"))]
fn stub_callee(rt: &tokio::runtime::Runtime, result: serde_json::Value) -> (u16, Seen) {
    let seen: Seen = Arc::default();
    let record = Arc::clone(&seen);
    let app = axum::Router::new().fallback(move |req: axum::extract::Request| {
        let record = Arc::clone(&record);
        let result = result.clone();
        async move {
            let auth = req
                .headers()
                .get("authorization")
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_string();
            record.lock().unwrap().push((req.uri().path().to_string(), auth));
            (
                [("x-caravan-rpc-version", "2"), ("content-type", "application/json")],
                serde_json::json!({"ok": true, "result": result}).to_string(),
            )
        }
    });
    let listener = rt
        .block_on(tokio::net::TcpListener::bind("127.0.0.1:0"))
        .unwrap();
    let port = listener.local_addr().unwrap().port();
    rt.spawn(async move { axum::serve(listener, app).await });
    (port, seen)
}

#[cfg(all(feature = "client", feature = "server"))]
#[test]
fn an_inproc_table_entry_calls_the_local_provider() {
    in_child!(
        "an_inproc_table_entry_calls_the_local_provider",
        &[("CARAVAN_RPC_PEERS", r#"{"InprocSeam":{"mode":"inproc"}}"#)],
        async {
            provide::<dyn InprocSeam>(Arc::new(InprocImpl));
            let c = client::<dyn InprocSeam>();
            assert_eq!(c.value().unwrap(), 42);
            // Its calls stay in process: it has no wire client.
            assert!(matches!(
                client_with::<InprocSeamHttpClient>(ClientOptions::new()),
                Err(ClientError::NotRemote("InprocSeam"))
            ));
        }
    )
}

#[cfg(all(feature = "client", feature = "server"))]
#[test]
fn an_http_table_entry_calls_the_remote_callee() {
    const TEST: &str = "an_http_table_entry_calls_the_remote_callee";
    if support::child(TEST) {
        provide::<dyn HttpSeam>(Arc::new(HttpSeamLocal));
        assert_eq!(client::<dyn HttpSeam>().label().unwrap(), "remote");
        return;
    }
    let rt = support::runtime();
    let (port, seen) = stub_callee(&rt, serde_json::json!("remote"));
    let peers = format!(r#"{{"HttpSeam":{{"mode":"http","url":"http://127.0.0.1:{port}"}}}}"#);
    let out = support::spawn(
        TEST,
        &[("CARAVAN_RPC_PEERS", &peers), ("CARAVAN_RPC_SHARED_SECRET", "s")],
    );
    support::assert_exit(&out, 0);
    assert_eq!(
        *seen.lock().unwrap(),
        [("/_caravan/rpc/HttpSeam/label".to_string(), "Bearer s".to_string())]
    );
}

/// An explicit token argument and a setting are told apart by type: a
/// `tokenSetting` may name a setting called `explicit`, whose value is sent
/// and checked like any other setting's (`wire/startup-v2.md` §7.2, §7.4).
/// `TEST_TOKEN` set gives the client that explicit argument.
#[cfg(all(feature = "client", feature = "server"))]
#[test]
fn a_token_setting_named_explicit_is_a_setting() {
    const TEST: &str = "a_token_setting_named_explicit_is_a_setting";
    if support::child(TEST) {
        provide::<dyn HttpSeam>(Arc::new(HttpSeamLocal));
        let mut options = ClientOptions::new();
        if let Ok(token) = std::env::var("TEST_TOKEN") {
            options = options.token(token);
        }
        match client_with::<dyn HttpSeam>(options) {
            Ok(c) => println!("called: {}", c.label().unwrap()),
            Err(ClientError::Refused(r)) => println!("refused: {}", r.line()),
            Err(e) => panic!("{e}"),
        }
        return;
    }
    let run = |value: &str, token: Option<&str>| {
        let rt = support::runtime();
        let (port, seen) = stub_callee(&rt, serde_json::json!("remote"));
        let peers = format!(
            r#"{{"HttpSeam":{{"mode":"http","url":"http://127.0.0.1:{port}","tokenSetting":"explicit"}}}}"#
        );
        let mut settings = vec![("CARAVAN_RPC_PEERS", peers.as_str()), ("explicit", value)];
        if let Some(token) = token {
            settings.push(("TEST_TOKEN", token));
        }
        let out = support::spawn(TEST, &settings);
        support::assert_exit(&out, 0);
        let stdout = String::from_utf8_lossy(&out.stdout).into_owned();
        let auth: Vec<String> = seen.lock().unwrap().iter().map(|(_, a)| a.clone()).collect();
        (stdout, auth)
    };
    // The setting's value reaches the callee.
    let (stdout, auth) = run("from-setting", None);
    assert!(stdout.contains("called: remote"), "{stdout}");
    assert_eq!(auth, ["Bearer from-setting"]);
    // An invalid value in that selected setting refuses, naming the setting.
    let (stdout, auth) = run("from setting", None);
    assert!(stdout.contains("refused: caravan-rpc: refused: token-invalid: explicit"), "{stdout}");
    assert!(auth.is_empty(), "{auth:?}");
    // A real explicit argument wins over it.
    let (stdout, auth) = run("from-setting", Some("from-argument"));
    assert!(stdout.contains("called: remote"), "{stdout}");
    assert_eq!(auth, ["Bearer from-argument"]);
    // An explicit empty argument is selected and sends no header; the
    // malformed setting it shadows is not checked.
    let (stdout, auth) = run("from setting", Some(""));
    assert!(stdout.contains("called: remote"), "{stdout}");
    assert_eq!(auth, [""]);
    // An explicit argument outside the grammar is named as the argument.
    let (stdout, auth) = run("from-setting", Some("from argument"));
    assert!(stdout.contains("refused: caravan-rpc: refused: token-invalid: token"), "{stdout}");
    assert!(!stdout.contains("from argument"), "{stdout}");
    assert!(auth.is_empty(), "{auth:?}");
}

#[cfg(all(feature = "client", feature = "server"))]
#[test]
fn a_function_table_entry_calls_the_remote_callee_signed() {
    const TEST: &str = "a_function_table_entry_calls_the_remote_callee_signed";
    if support::child(TEST) {
        provide::<dyn LambdaSeam>(Arc::new(LambdaImpl));
        assert_eq!(client::<dyn LambdaSeam>().anything().unwrap(), 70);
        return;
    }
    let rt = support::runtime();
    let (port, seen) = stub_callee(&rt, serde_json::json!(70));
    let peers = format!(r#"{{"LambdaSeam":{{"mode":"function","url":"http://127.0.0.1:{port}"}}}}"#);
    let out = support::spawn(
        TEST,
        &[
            ("CARAVAN_RPC_PEERS", &peers),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE"),
            ("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"),
            ("AWS_REGION", "us-east-1"),
            ("AWS_EC2_METADATA_DISABLED", "true"),
        ],
    );
    support::assert_exit(&out, 0);
    let seen = seen.lock().unwrap();
    assert_eq!(seen.len(), 1, "{seen:?}");
    assert_eq!(seen[0].0, "/_caravan/rpc/LambdaSeam/anything");
    // Signed by the platform, never sent the bearer token.
    assert!(seen[0].1.starts_with("AWS4-HMAC-SHA256 "), "{seen:?}");
}

#[wagon]
trait AlphaSeam: Send + Sync {
    fn tag(&self) -> Result<String, RpcError>;
}

#[wagon]
trait BetaSeam: Send + Sync {
    fn tag(&self) -> Result<String, RpcError>;
}

struct AlphaImpl;
impl AlphaSeam for AlphaImpl {
    fn tag(&self) -> Result<String, RpcError> {
        Ok("alpha".to_string())
    }
}

struct BetaImpl;
impl BetaSeam for BetaImpl {
    fn tag(&self) -> Result<String, RpcError> {
        Ok("beta".to_string())
    }
}

#[test]
fn distinct_traits_are_keyed_independently() {
    provide::<dyn AlphaSeam>(Arc::new(AlphaImpl));
    provide::<dyn BetaSeam>(Arc::new(BetaImpl));

    assert_eq!(client::<dyn AlphaSeam>().tag().unwrap(), "alpha");
    assert_eq!(client::<dyn BetaSeam>().tag().unwrap(), "beta");
}

#[wagon(local)]
trait LocalCounter: Send + Sync {
    fn get(&self) -> usize;
    fn incr(&self);
}

struct AtomicCounter(std::sync::atomic::AtomicUsize);
impl LocalCounter for AtomicCounter {
    fn get(&self) -> usize {
        self.0.load(std::sync::atomic::Ordering::SeqCst)
    }
    fn incr(&self) {
        self.0.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    }
}

#[wagon(identity)]
trait LegacyIdentitySeam: Send + Sync {
    fn peek(&self) -> &str;
}

#[test]
fn local_and_identity_wagons_register_metadata_and_run_inproc() {
    provide::<dyn LocalCounter>(Arc::new(AtomicCounter(0.into())));

    let a = client::<dyn LocalCounter>();
    let b = client::<dyn LocalCounter>();
    a.incr();
    b.incr();
    assert_eq!(a.get(), 2);
    assert_eq!(b.get(), 2);

    assert_eq!(
        wagon_metadata("LocalCounter"),
        Some(&WagonMetadata {
            interface_name: "LocalCounter",
            local_only: true,
        })
    );
    assert_eq!(
        wagon_metadata("LegacyIdentitySeam"),
        Some(&WagonMetadata {
            interface_name: "LegacyIdentitySeam",
            local_only: true,
        })
    );
}

#[wagon(local)]
trait LocalVersion: Send + Sync {
    fn version(&self) -> i64;
}

struct Version(i64);
impl LocalVersion for Version {
    fn version(&self) -> i64 {
        self.0
    }
}

/// The documented exception for a `#[wagon(local)]` trait: its client is the
/// provider registered when the client was built. Building it before
/// `provide` panics (and `client_with` says so); after a replacement, a saved
/// client keeps the provider it was built with and a new client gets the
/// replacement.
#[cfg(all(feature = "client", feature = "server"))]
#[test]
fn a_local_only_client_is_the_provider_registered_when_built() {
    in_child!(
        "a_local_only_client_is_the_provider_registered_when_built",
        &[],
        async {
            let early = std::panic::catch_unwind(|| client::<dyn LocalVersion>());
            let message = early.map(|_| ()).unwrap_err();
            let message = message.downcast_ref::<String>().unwrap();
            assert!(message.contains("no impl registered"), "{message}");
            assert!(matches!(
                client_with::<dyn LocalVersion>(ClientOptions::new()),
                Err(ClientError::NoProvider(_))
            ));

            provide::<dyn LocalVersion>(Arc::new(Version(1)));
            let saved = client::<dyn LocalVersion>();
            provide::<dyn LocalVersion>(Arc::new(Version(2)));
            assert_eq!(saved.version(), 1);
            assert_eq!(client::<dyn LocalVersion>().version(), 2);
        }
    )
}
