//! A caller generated with `include_interface!("…", caller)`: it calls an
//! interface declared elsewhere, with that interface's version, and this
//! process can neither provide nor serve it. A role that names it is refused
//! `no-provider`, in the contract's order; a process serving its own
//! declaration calls the caller's interface remotely.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::sync::{Arc, Mutex};

use async_trait::async_trait;

use caravan_rpc::codec::{HEADER_INTERFACE, HEADER_WIRE_VERSION};
use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, client, client_with, provide, wagon};

/// `Billing`, declared elsewhere: this code only calls it.
pub mod billing {
    caravan_rpc::include_interface!("caller/billing.interface.json", caller);
}

use billing::Billing;

/// `Orders`, declared here: this process provides and serves it, and charges
/// through `Billing`.
#[wagon]
pub trait Orders: Send + Sync {
    async fn place(&self, amount: i64) -> Result<i64, RpcError>;
}

struct Desk;

#[async_trait]
impl Orders for Desk {
    async fn place(&self, amount: i64) -> Result<i64, RpcError> {
        client::<dyn Billing>().charge(amount).await
    }
}

/// A remote `Billing` on `port` (`0` for any): it answers every call with
/// `amount + 1` and records the interface header of each request.
async fn remote_billing(port: u16) -> (String, Arc<Mutex<Vec<String>>>) {
    use axum::body::Body;
    let headers: Arc<Mutex<Vec<String>>> = Arc::default();
    let router = {
        let headers = Arc::clone(&headers);
        axum::Router::new().fallback(move |req: axum::extract::Request| {
            let headers = Arc::clone(&headers);
            async move {
                let header = req
                    .headers()
                    .get(HEADER_INTERFACE)
                    .and_then(|v| v.to_str().ok())
                    .unwrap_or("")
                    .to_owned();
                headers.lock().unwrap().push(header);
                let bytes = axum::body::to_bytes(req.into_body(), 1 << 16).await.unwrap();
                let args: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
                let amount = args["args"]["amount"].as_i64().unwrap();
                axum::response::Response::builder()
                    .status(axum::http::StatusCode::OK)
                    .header(HEADER_WIRE_VERSION, "2")
                    .header("Content-Type", "application/json")
                    .body(Body::from(format!(r#"{{"ok":true,"result":{}}}"#, amount + 1)))
                    .unwrap()
            }
        })
    };
    let listener = tokio::net::TcpListener::bind(("127.0.0.1", port)).await.expect("bind");
    let port = listener.local_addr().expect("address").port();
    tokio::spawn(async move { axum::serve(listener, router).await.expect("serve") });
    (format!("http://127.0.0.1:{port}"), headers)
}

/// The caller registers its interface with the description's version, and
/// calls a remote provider with that identity.
#[test]
fn a_caller_calls_a_remote_provider_with_its_version() {
    in_child!(
        "a_caller_calls_a_remote_provider_with_its_version",
        &[],
        async {
            let metadata = caravan_rpc::wagon_metadata("Billing").expect("registered");
            assert_eq!(metadata.version, Some("1.2.0"));

            let (base, headers) = remote_billing(0).await;
            let billing = client_with::<dyn Billing>(ClientOptions::new().url(&base)).unwrap();
            assert_eq!(billing.charge(41).await.unwrap(), 42);
            assert_eq!(*headers.lock().unwrap(), ["Billing@1.2.0"]);
        }
    )
}

/// A call that stays in process finds no provider, and says where one can be.
#[test]
fn an_unsplit_caller_names_where_a_provider_can_be() {
    in_child!(
        "an_unsplit_caller_names_where_a_provider_can_be",
        &[],
        async {
            let err = client::<dyn Billing>().charge(1).await.unwrap_err();
            assert!(
                err.to_string().contains(
                    "Billing has no provider in this process: provide one where Billing is declared, or name a remote one in CARAVAN_RPC_PEER_BILLING"
                ),
                "{err}"
            );
        }
    )
}

/// The refusal a mount of the role's interfaces returns, in a fresh child
/// with `settings`; `Orders` is provided.
fn mount_refusal(test: &str, settings: &[(&str, &str)], expected: &str) {
    if support::child(test) {
        provide::<dyn Orders>(Arc::new(Desk));
        let refusal = Mount::new()
            .build()
            .unwrap_err()
            .refusal()
            .cloned()
            .expect("a start-up refusal");
        assert_eq!(refusal.line(), expected);
        return;
    }
    let out = support::spawn(test, settings);
    support::assert_exit(&out, 0);
}

/// A role that serves the caller is refused `no-provider`: the caller cannot
/// have one here.
#[test]
fn serving_a_caller_is_refused_no_provider() {
    mount_refusal(
        "serving_a_caller_is_refused_no_provider",
        &[
            ("CARAVAN_RPC_ROLE", "serve:Billing"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
        ],
        "caravan-rpc: refused: no-provider: Billing",
    );
}

/// `no-provider` (11) comes before `token-missing` (12): with no token at
/// all, the role naming the caller and the provided `Orders` is refused for
/// the caller alone.
#[test]
fn no_provider_for_a_caller_comes_before_token_missing() {
    mount_refusal(
        "no_provider_for_a_caller_comes_before_token_missing",
        &[("CARAVAN_RPC_ROLE", "serve:Billing,Orders")],
        "caravan-rpc: refused: no-provider: Billing",
    );
}

/// `body-limit-invalid` (10) comes before `no-provider` (11).
#[test]
fn an_earlier_check_comes_before_no_provider_for_a_caller() {
    mount_refusal(
        "an_earlier_check_comes_before_no_provider_for_a_caller",
        &[
            ("CARAVAN_RPC_ROLE", "serve:Billing"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", "0"),
        ],
        "caravan-rpc: refused: body-limit-invalid: CARAVAN_RPC_MAX_BODY_BYTES",
    );
}

/// `run` with a role that serves the caller prints the refusal and exits 2.
#[test]
fn run_refuses_a_role_that_serves_a_caller() {
    const NAME: &str = "run_refuses_a_role_that_serves_a_caller";
    if support::child(NAME) {
        support::runtime().block_on(async {
            let _ = caravan_rpc::run(|| async { Ok::<(), String>(()) }).await;
        });
        unreachable!("a refusal exits");
    }
    let out = support::spawn(
        NAME,
        &[
            ("CARAVAN_RPC_ROLE", "serve:Billing"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
        ],
    );
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: no-provider: Billing"]
    );
}

/// A process whose role serves `Orders` calls the caller's `Billing` at the
/// address its setting names, with `Billing`'s version.
#[test]
fn a_process_serving_orders_calls_billing_remotely() {
    const NAME: &str = "a_process_serving_orders_calls_billing_remotely";
    if support::child(NAME) {
        support::runtime().block_on(async {
            let port: u16 = std::env::var("TEST_BILLING_PORT").unwrap().parse().unwrap();
            let (_, headers) = remote_billing(port).await;
            provide::<dyn Orders>(Arc::new(Desk));
            let mounted = Mount::new().build().expect("the serving checks pass");
            let orders_port = support::serve_routes(mounted.routes::<()>()).await;
            let orders = client_with::<dyn Orders>(
                ClientOptions::new().url(format!("http://127.0.0.1:{orders_port}")),
            )
            .unwrap();
            assert_eq!(orders.place(9).await.unwrap(), 10);
            assert_eq!(*headers.lock().unwrap(), ["Billing@1.2.0"]);
        });
        return;
    }
    let port = support::free_port();
    let port_text = port.to_string();
    let address = format!("http://127.0.0.1:{port}");
    let out = support::spawn(
        NAME,
        &[
            ("CARAVAN_RPC_ROLE", "serve:Orders"),
            ("CARAVAN_RPC_AUTH", "none"),
            ("CARAVAN_RPC_PEER_BILLING", &address),
            ("TEST_BILLING_PORT", &port_text),
        ],
    );
    support::assert_exit(&out, 0);
}
