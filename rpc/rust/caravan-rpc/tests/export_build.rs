//! An executable that contains a wagon compiled in an export build neither
//! serves nor calls it with its unchecked identity.
//!
//! The mark is part of the compiled wagon (`WagonMetadata::__export_build`);
//! nothing here sets or reads `CARAVAN_EXPORT`. This binary registers two
//! marked wagons beside the unmarked ones it also declares.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use serde::{Deserialize, Serialize};

use caravan_rpc::codec::{HEADER_INTERFACE, HEADER_WIRE_VERSION};
use caravan_rpc::function::FunctionAdapter;
use caravan_rpc::mount::Mount;
use caravan_rpc::{
    BuildError, ClientOptions, RpcContractError, RpcError, Serve, WagonMetadata, WireShape, client,
    client_with, provide, wagon,
};

/// A wagon with no description and no mark.
#[wagon]
pub trait Plain: Send + Sync {
    fn ping(&self) -> Result<(), RpcError>;
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

/// A wagon with a description and no mark.
#[wagon(description = "trybuild/descriptions/forest.interface.json")]
pub trait Forest: Send + Sync {
    fn grow(&self, root: Node) -> Result<Node, RpcError>;
}

struct Impl;

impl Plain for Impl {
    fn ping(&self) -> Result<(), RpcError> {
        Ok(())
    }
}

// What the macro registers for a wagon compiled in an export build. It names
// no trait here: a second registration under the name of a real wagon is a
// setting collision for the caller checks.
//
// When this test binary is itself compiled with `CARAVAN_EXPORT` set, the macro
// marks `Forest` for real, and this entry is left unmarked so the binary holds
// exactly one marked wagon in either build.
caravan_rpc::__macro_support::inventory::submit! {
    if BUILT_FOR_EXPORT {
        WagonMetadata::__new("ExportOnly", false, Some("1.0.0"))
    } else {
        WagonMetadata::__new("ExportOnly", false, Some("1.0.0")).__in_export_build()
    }
}

/// Whether this test binary was compiled with `CARAVAN_EXPORT` set to a
/// non-empty value (the rule that makes the macro mark described wagons).
const BUILT_FOR_EXPORT: bool = match option_env!("CARAVAN_EXPORT") {
    Some(value) => !value.is_empty(),
    None => false,
};

/// The wagon the export-build errors name: the first marked wagon by name.
const MARKED_WAGON: &str = if BUILT_FOR_EXPORT { "Forest" } else { "ExportOnly" };

const SERVE_LINE: &str = if BUILT_FOR_EXPORT {
    "caravan-rpc: cannot serve: this executable was built with CARAVAN_EXPORT set (wagon Forest); such a build only writes the interface description; build again without CARAVAN_EXPORT"
} else {
    "caravan-rpc: cannot serve: this executable was built with CARAVAN_EXPORT set (wagon ExportOnly); such a build only writes the interface description; build again without CARAVAN_EXPORT"
};

/// A server that records every request and answers `null` (or a tree).
async fn recorder() -> (String, Arc<AtomicUsize>, Arc<Mutex<Vec<String>>>) {
    use axum::body::Body;
    let hits = Arc::new(AtomicUsize::new(0));
    let headers: Arc<Mutex<Vec<String>>> = Arc::default();
    let router = {
        let hits = Arc::clone(&hits);
        let headers = Arc::clone(&headers);
        axum::Router::new().fallback(move |req: axum::extract::Request| {
            let hits = Arc::clone(&hits);
            let headers = Arc::clone(&headers);
            async move {
                hits.fetch_add(1, Ordering::SeqCst);
                let header = req
                    .headers()
                    .get(HEADER_INTERFACE)
                    .and_then(|v| v.to_str().ok())
                    .unwrap_or("")
                    .to_owned();
                headers.lock().unwrap().push(header);
                let body = if req.uri().path().ends_with("/grow") {
                    r#"{"ok":true,"result":{"children":[],"label":"x"}}"#
                } else {
                    r#"{"ok":true,"result":null}"#
                };
                axum::response::Response::builder()
                    .status(axum::http::StatusCode::OK)
                    .header(HEADER_WIRE_VERSION, "2")
                    .header("Content-Type", "application/json")
                    .body(Body::from(body))
                    .unwrap()
            }
        })
    };
    let port = support::serve_routes(router).await;
    (format!("http://127.0.0.1:{port}"), hits, headers)
}

fn assert_export_error(result: Result<(), RpcError>, line: &str) {
    match result {
        Err(RpcError::Contract(RpcContractError {
            status,
            code,
            message,
            ..
        })) => {
            assert_eq!(status, 0, "a call that was not attempted has no status");
            assert_eq!(code, "export-build");
            assert_eq!(message, line);
        }
        other => panic!("expected the export-build error, got {other:?}"),
    }
}

/// A bare wagon calls as before. The described wagon `Forest` calls as before
/// in an ordinary build; when this test binary itself is compiled with
/// `CARAVAN_EXPORT` set, `Forest` carries the mark, and then its call sends
/// nothing and returns the export-build error. A call that stays in this
/// process sends no identity and is never refused.
#[test]
fn calls_go_out_unless_the_wagon_was_built_for_export() {
    in_child!(
        "calls_go_out_unless_the_wagon_was_built_for_export",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            let (base, hits, headers) = recorder().await;

            let plain = client_with::<dyn Plain>(ClientOptions::new().url(&base)).unwrap();
            plain.ping().unwrap();

            let forest_marked =
                caravan_rpc::wagon_metadata("Forest").is_some_and(|m| m.__export_build());
            let forest = client_with::<dyn Forest>(ClientOptions::new().url(&base)).unwrap();
            let grown = forest.grow(Node {
                label: "root".to_owned(),
                children: Vec::new(),
            });
            if forest_marked {
                assert_export_error(
                    grown.map(|_| ()),
                    "caravan-rpc: cannot call: this executable was built with CARAVAN_EXPORT set (wagon Forest); such a build only writes the interface description; build again without CARAVAN_EXPORT",
                );
                assert_eq!(hits.load(Ordering::SeqCst), 1, "only the bare call was sent");
                assert_eq!(*headers.lock().unwrap(), vec!["Plain".to_owned()]);
            } else {
                grown.unwrap();
                assert_eq!(hits.load(Ordering::SeqCst), 2);
                assert_eq!(
                    *headers.lock().unwrap(),
                    vec!["Plain".to_owned(), "Forest@1.0.0".to_owned()]
                );
            }

            // With a provider registered here and no remote callee, the call
            // stays in process.
            provide::<dyn Plain>(Arc::new(Impl));
            client::<dyn Plain>().ping().unwrap();
            assert_eq!(hits.load(Ordering::SeqCst), if forest_marked { 1 } else { 2 });
        }
    )
}

/// Run `body` in a fresh child that must exit with `status`; return the
/// child's standard-error lines that start with `caravan-rpc:`.
fn child_exits(name: &str, settings: &[(&str, &str)], status: i32) -> Vec<String> {
    let out = support::spawn(name, settings);
    support::assert_exit(&out, status);
    String::from_utf8_lossy(&out.stderr)
        .lines()
        .filter(|l| l.starts_with("caravan-rpc:"))
        .map(str::to_owned)
        .collect()
}

fn assert_port_free(port: u16) {
    std::net::TcpListener::bind(("127.0.0.1", port))
        .unwrap_or_else(|e| panic!("port {port} should be free: {e}"));
}

/// `run` prints one line and exits `1` (not the refusal's `2`) before any
/// socket opens, for a role that serves, for no role at all, and for a role the
/// start-up checks would refuse.
#[test]
fn run_stops_before_binding() {
    const NAME: &str = "run_stops_before_binding";
    if support::child(NAME) {
        support::runtime().block_on(async {
            let _ = caravan_rpc::run(|| async { Ok::<(), String>(()) }).await;
        });
        panic!("run returned");
    }
    let port = support::free_port();
    let port_text = port.to_string();
    for role in ["serve:Plain", "main+serve:Plain", "", "serve:NoSuchWagon"] {
        let mut settings = vec![("PORT", port_text.as_str()), ("CARAVAN_RPC_AUTH", "none")];
        if !role.is_empty() {
            settings.push(("CARAVAN_RPC_ROLE", role));
        }
        let lines = child_exits(NAME, &settings, 1);
        assert_eq!(lines, vec![SERVE_LINE.to_owned()], "role {role:?}");
        assert_port_free(port);
    }
}

/// `run_or_serve` does the same, also under the function platform's rule.
#[test]
fn run_or_serve_stops_before_binding() {
    const NAME: &str = "run_or_serve_stops_before_binding";
    if support::child(NAME) {
        support::runtime().block_on(async {
            let _ = caravan_rpc::run_or_serve(|| async { Ok(()) }).await;
        });
        panic!("run_or_serve returned");
    }
    let port = support::free_port();
    let port_text = port.to_string();
    let settings = [
        ("PORT", port_text.as_str()),
        ("CARAVAN_RPC_AUTH", "none"),
        ("CARAVAN_RPC_ROLE", "serve:Plain"),
    ];
    assert_eq!(child_exits(NAME, &settings, 1), vec![SERVE_LINE.to_owned()]);
    assert_port_free(port);
    let mut on_a_function_platform = settings.to_vec();
    on_a_function_platform.push(("AWS_LAMBDA_RUNTIME_API", "127.0.0.1:1"));
    assert_eq!(
        child_exits(NAME, &on_a_function_platform, 1),
        vec![SERVE_LINE.to_owned()]
    );
}

/// `Serve::run` returns an error (an `io::Error` of kind `Other`) and opens no
/// socket: the port it was given is still free afterwards.
#[test]
fn serve_returns_an_error_and_opens_no_socket() {
    in_child!(
        "serve_returns_an_error_and_opens_no_socket",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            provide::<dyn Plain>(Arc::new(Impl));
            let port = support::free_port();
            let err = Serve::new()
                .interface::<dyn Plain>()
                .port(port)
                .run()
                .await
                .expect_err("an export build does not serve");
            assert_eq!(err.kind(), std::io::ErrorKind::Other);
            assert_eq!(err.to_string(), SERVE_LINE);
            assert_port_free(port);
        }
    )
}

/// `FunctionAdapter::run` returns an error before it builds a handler or
/// accepts an event.
#[test]
fn the_function_adapter_returns_an_error_before_any_event() {
    in_child!(
        "the_function_adapter_returns_an_error_before_any_event",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            provide::<dyn Plain>(Arc::new(Impl));
            let err = FunctionAdapter::new()
                .interface::<dyn Plain>()
                .run()
                .await
                .expect_err("an export build does not serve");
            assert_eq!(err.to_string(), SERVE_LINE);
        }
    )
}

/// Both builders return the export-build error to the application, naming the
/// wagon, with nothing served or owned afterwards.
#[test]
fn both_builders_return_the_export_build_error_and_serve_nothing() {
    in_child!(
        "both_builders_return_the_export_build_error_and_serve_nothing",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            provide::<dyn Plain>(Arc::new(Impl));
            let check = |error: BuildError| {
                assert_eq!(error.to_string(), SERVE_LINE);
                assert!(error.refusal().is_none());
                match &error {
                    BuildError::ExportBuild { wagon, .. } => assert_eq!(wagon, MARKED_WAGON),
                    other => panic!("expected the export-build error, got {other:?}"),
                }
            };
            check(Mount::new().interface::<dyn Plain>().build().unwrap_err());
            check(FunctionAdapter::new().interface::<dyn Plain>().build().unwrap_err());
            // Naming no interface (the role's) is the same.
            check(Mount::new().build().unwrap_err());
            check(FunctionAdapter::new().build().unwrap_err());

            fn mount() -> Result<(), Box<dyn std::error::Error>> {
                Mount::new().interface::<dyn Plain>().build()?;
                Ok(())
            }
            assert_eq!(mount().unwrap_err().to_string(), SERVE_LINE);

            // Nothing was registered as served, so no failed build left an owner
            // behind: serving has not begun, and a client of the interface still
            // calls the provider registered here.
            assert_eq!(caravan_rpc::startup::__serving_now(), None);
            client::<dyn Plain>().ping().unwrap();
        }
    )
}

/// The export check comes before the settings are read and the serving checks
/// run: with a setting the checks would refuse, the answer is still the
/// export-build error, not a refusal.
#[test]
fn the_export_check_comes_before_any_refusal() {
    in_child!(
        "the_export_check_comes_before_any_refusal",
        &[("CARAVAN_RPC_ROLE", "not-a-role")],
        async {
            for error in [
                Mount::new().interface::<dyn Plain>().build().unwrap_err(),
                FunctionAdapter::new().interface::<dyn Plain>().build().unwrap_err(),
            ] {
                assert_eq!(error.to_string(), SERVE_LINE);
                assert!(error.refusal().is_none(), "{error:?}");
            }
        }
    )
}

/// A binary built under `CARAVAN_EXPORT` must be run with the variable absent:
/// the mark is in the binary, and nothing reads the variable at run time.
#[test]
fn a_binary_built_under_the_variable_runs_without_it() {
    if BUILT_FOR_EXPORT {
        assert!(
            std::env::var_os("CARAVAN_EXPORT").is_none(),
            "run this binary with CARAVAN_EXPORT absent from its environment"
        );
    }
    assert_eq!(
        caravan_rpc::wagon_metadata("Forest").is_some_and(|m| m.__export_build()),
        BUILT_FOR_EXPORT
    );
}
