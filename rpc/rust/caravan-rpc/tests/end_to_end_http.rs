//! End-to-end Wire 2 HTTP tests: 8-step check order, streaming body unread
//! before Step 6, several interfaces on one mount with per-interface tokens,
//! readiness/draining, timeouts, redirect non-replay, malformed 200 envelopes,
//! panic recovery, and 2-hop W3C trace propagation.
//!
//! Every server here is built by the one serving path (a mount, after the
//! serving checks) and every client by `client_with`, after the caller
//! checks. Each test runs in a fresh process with explicit settings.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::pin::Pin;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, OnceLock};
use std::task::{Context, Poll};
use std::time::Duration;

use axum::body::{Body, Bytes, HttpBody};
use axum::http::{Method, Request, StatusCode};
use http_body::Frame;
use async_trait::async_trait;
use serde_json::{Value, json};
use tower::ServiceExt;

use caravan_rpc::codec::{
    CODE_BAD_REQUEST, CODE_INTERFACE_MISMATCH, CODE_PAYLOAD_TOO_LARGE, CODE_UNAUTHENTICATED,
    CODE_UNAVAILABLE, CODE_UNKNOWN_INTERFACE, CODE_UNKNOWN_METHOD, CODE_UNSUPPORTED_VERSION,
    HEADER_AUTHORIZATION, HEADER_INTERFACE, HEADER_WIRE_VERSION, WIRE_VERSION,
};
use caravan_rpc::mount::Mount;
use caravan_rpc::{
    ClientOptions, RpcAuthError, RpcContractError, RpcError, RpcRemoteError, RpcTransportError,
    TraceContext, client_with, current_trace_context, provide, wagon, with_trace_context,
    with_trace_context_async,
};

#[wagon]
pub trait AlphaSvc: Send + Sync {
    fn ping(&self) -> Result<(), RpcError>;
    fn echo(&self, msg: String) -> Result<String, RpcError>;
    fn explode(&self) -> Result<(), RpcError>;
}

struct AlphaImpl;

impl AlphaSvc for AlphaImpl {
    fn ping(&self) -> Result<(), RpcError> {
        Ok(())
    }

    fn echo(&self, msg: String) -> Result<String, RpcError> {
        Ok(msg)
    }

    fn explode(&self) -> Result<(), RpcError> {
        panic!("simulated server panic");
    }
}

#[wagon]
pub trait BetaSvc: Send + Sync {
    fn tag(&self) -> Result<String, RpcError>;
}

struct BetaImpl;

impl BetaSvc for BetaImpl {
    fn tag(&self) -> Result<String, RpcError> {
        Ok("beta".to_string())
    }
}

/// Custom streaming body that flips `polled` to `true` the instant any byte
/// is requested. Proves Steps 1-5 never touch the request body.
struct SentinelBody {
    polled: Arc<AtomicBool>,
    data: Option<Bytes>,
}

impl HttpBody for SentinelBody {
    type Data = Bytes;
    type Error = std::io::Error;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        _cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        self.polled.store(true, Ordering::SeqCst);
        match self.data.take() {
            Some(b) => Poll::Ready(Some(Ok(Frame::data(b)))),
            None => Poll::Ready(None),
        }
    }
}

async fn spawn_router(router: axum::Router) -> u16 {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind");
    let port = listener.local_addr().expect("addr").port();
    tokio::spawn(async move {
        axum::serve(listener, router).await.expect("serve");
    });
    tokio::time::sleep(Duration::from_millis(30)).await;
    port
}

async fn read_response_json(resp: axum::response::Response) -> (u16, String, Value) {
    let status = resp.status().as_u16();
    let ver = resp
        .headers()
        .get(HEADER_WIRE_VERSION)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_string();
    let ct = resp
        .headers()
        .get(axum::http::header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("");
    assert_eq!(ct, "application/json");
    assert_eq!(ver, WIRE_VERSION);
    let body = axum::body::to_bytes(resp.into_body(), 1024 * 1024)
        .await
        .expect("read body");
    let v: Value = serde_json::from_slice(&body).expect("valid json");
    (status, ver, v)
}

#[test]
fn steps_1_through_5_never_poll_request_body() {
    in_child!(
        "steps_1_through_5_never_poll_request_body",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "secret-token"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", "64"),
        ],
        steps_1_through_5()
    )
}

async fn steps_1_through_5() {
    provide::<dyn AlphaSvc>(Arc::new(AlphaImpl));
    let mounted = Mount::new().interface::<dyn AlphaSvc>().build().unwrap();
    let router: axum::Router = mounted.routes();
    let handle = mounted.handle();

    let cases: Vec<(&str, &str, Vec<(&str, &str)>, bool, u16, &str)> = vec![
        // Step 1: missing version
        (
            "step1",
            "/_caravan/rpc/Unknown/missing",
            vec![("Content-Type", "application/json")],
            false,
            400,
            CODE_UNSUPPORTED_VERSION,
        ),
        // Step 2: invalid auth on known interface
        (
            "step2-known",
            "/_caravan/rpc/AlphaSvc/ping",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer wrong"),
            ],
            false,
            401,
            CODE_UNAUTHENTICATED,
        ),
        // Step 2: invalid auth on unknown interface
        (
            "step2-unknown",
            "/_caravan/rpc/Unknown/ping",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer wrong"),
            ],
            false,
            401,
            CODE_UNAUTHENTICATED,
        ),
        // Step 3: draining beats route and oversized body
        (
            "step3-draining",
            "/_caravan/rpc/Unknown/missing",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer secret-token"),
            ],
            true,
            503,
            CODE_UNAVAILABLE,
        ),
        // Step 4: unknown interface with valid shared token
        (
            "step4-iface",
            "/_caravan/rpc/Unknown/ping",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer secret-token"),
            ],
            false,
            404,
            CODE_UNKNOWN_INTERFACE,
        ),
        // Step 4: unknown method
        (
            "step4-method",
            "/_caravan/rpc/AlphaSvc/missing",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer secret-token"),
            ],
            false,
            404,
            CODE_UNKNOWN_METHOD,
        ),
        // Step 5: interface mismatch (@version on undescribed)
        (
            "step5-iface-hdr",
            "/_caravan/rpc/AlphaSvc/ping",
            vec![
                ("Content-Type", "application/json"),
                (HEADER_WIRE_VERSION, "2"),
                (HEADER_AUTHORIZATION, "Bearer secret-token"),
                (HEADER_INTERFACE, "AlphaSvc@1.0.0"),
            ],
            false,
            400,
            CODE_INTERFACE_MISMATCH,
        ),
    ];

    for (label, path, headers, draining, expect_status, expect_code) in cases {
        handle.set_draining(draining);
        let polled = Arc::new(AtomicBool::new(false));
        let body = Body::new(SentinelBody {
            polled: Arc::clone(&polled),
            data: Some(Bytes::from(vec![b'x'; 1024])),
        });
        let mut req_builder = Request::builder().method(Method::POST).uri(path);
        for (k, v) in headers {
            req_builder = req_builder.header(k, v);
        }
        let req = req_builder.body(body).expect("build req");
        let resp = router.clone().oneshot(req).await.expect("oneshot");
        let (status, _, payload) = read_response_json(resp).await;
        assert_eq!(status, expect_status, "{label}: status mismatch");
        assert_eq!(
            payload["error"]["code"].as_str(),
            Some(expect_code),
            "{label}: code mismatch ({payload})"
        );
        assert!(
            !polled.load(Ordering::SeqCst),
            "{label}: body must NOT be polled before Step 6"
        );
    }

    // Step 6: oversized streaming body without Content-Length returns 413.
    handle.set_draining(false);
    let polled = Arc::new(AtomicBool::new(false));
    let body = Body::new(SentinelBody {
        polled: Arc::clone(&polled),
        data: Some(Bytes::from(vec![b'a'; 128])),
    });
    let req = Request::builder()
        .method(Method::POST)
        .uri("/_caravan/rpc/AlphaSvc/ping")
        .header("Content-Type", "application/json")
        .header(HEADER_WIRE_VERSION, "2")
        .header(HEADER_AUTHORIZATION, "Bearer secret-token")
        .header(HEADER_INTERFACE, "AlphaSvc")
        .body(body)
        .expect("build req");
    let resp = router.clone().oneshot(req).await.expect("oneshot");
    let (status, _, payload) = read_response_json(resp).await;
    assert_eq!(status, 413);
    assert_eq!(payload["error"]["code"].as_str(), Some(CODE_PAYLOAD_TOO_LARGE));
    assert!(polled.load(Ordering::SeqCst));
}

/// A client of `I` at `url` with `token`, after the caller checks.
fn remote<I: ?Sized + Send + Sync + 'static>(url: &str, token: &str) -> Arc<I> {
    client_with::<I>(ClientOptions::new().url(url).token(token)).unwrap()
}

#[test]
fn multi_interface_mount_and_per_interface_tokens() {
    in_child!(
        "multi_interface_mount_and_per_interface_tokens",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "shared-token"),
            ("CARAVAN_RPC_TOKEN_ALPHA_SVC", "alpha-only-token"),
        ],
        async {
            provide::<dyn AlphaSvc>(Arc::new(AlphaImpl));
            provide::<dyn BetaSvc>(Arc::new(BetaImpl));
            let mounted = Mount::new()
                .interface::<dyn AlphaSvc>()
                .interface::<dyn BetaSvc>()
                .build()
                .unwrap();
            let port = support::serve_routes(mounted.routes()).await;
            let base_url = format!("http://127.0.0.1:{port}");

            // Alpha requires its per-interface token; shared token is rejected with 401.
            let alpha_wrong = remote::<dyn AlphaSvc>(&base_url, "shared-token");
            assert!(matches!(
                alpha_wrong.echo("hi".into()),
                Err(RpcError::Auth(RpcAuthError { status: 401, .. }))
            ));

            let alpha_ok = remote::<dyn AlphaSvc>(&base_url, "alpha-only-token");
            assert_eq!(alpha_ok.echo("hello".into()).unwrap(), "hello");

            // Beta uses the shared fallback token.
            let beta_ok = remote::<dyn BetaSvc>(&base_url, "shared-token");
            assert_eq!(beta_ok.tag().unwrap(), "beta");
        }
    )
}

#[test]
fn health_probe_and_draining_leak_zero_names() {
    in_child!(
        "health_probe_and_draining_leak_zero_names",
        &[("CARAVAN_RPC_AUTH", "none")],
        health_probe_and_draining()
    )
}

async fn health_probe_and_draining() {
    provide::<dyn AlphaSvc>(Arc::new(AlphaImpl));
    let mounted = Mount::new().interface::<dyn AlphaSvc>().build().unwrap();
    let router: axum::Router = mounted.routes();
    let handle = mounted.handle();

    let req = Request::builder()
        .method(Method::GET)
        .uri("/_caravan/health")
        .body(Body::empty())
        .unwrap();
    let resp = router.clone().oneshot(req).await.unwrap();
    let (status, _, payload) = read_response_json(resp).await;
    assert_eq!(status, 200);
    assert_eq!(payload, json!({"ok": true}));

    handle.set_draining(true);
    let req2 = Request::builder()
        .method(Method::GET)
        .uri("/_caravan/health")
        .body(Body::empty())
        .unwrap();
    let resp2 = router.clone().oneshot(req2).await.unwrap();
    let (status2, _, payload2) = read_response_json(resp2).await;
    assert_eq!(status2, 503);
    assert_eq!(payload2["error"]["code"].as_str(), Some(CODE_UNAVAILABLE));
    assert!(!payload2.to_string().contains("AlphaSvc"));

    // Non-GET health -> 405 bad-request.
    let req3 = Request::builder()
        .method(Method::POST)
        .uri("/_caravan/health")
        .body(Body::empty())
        .unwrap();
    let resp3 = router.clone().oneshot(req3).await.unwrap();
    let (status3, _, payload3) = read_response_json(resp3).await;
    assert_eq!(status3, 405);
    assert_eq!(payload3["error"]["code"].as_str(), Some(CODE_BAD_REQUEST));
}

#[test]
fn server_panic_returns_500_internal_with_wire_headers() {
    in_child!(
        "server_panic_returns_500_internal_with_wire_headers",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            provide::<dyn AlphaSvc>(Arc::new(AlphaImpl));
            let mounted = Mount::new().interface::<dyn AlphaSvc>().build().unwrap();
            let port = support::serve_routes(mounted.routes()).await;
            let base_url = format!("http://127.0.0.1:{port}");

            let client = client_with::<dyn AlphaSvc>(ClientOptions::new().url(base_url)).unwrap();
            let err = client.explode().expect_err("panic maps to transport 500");
            match err {
                RpcError::Transport(RpcTransportError { status, code, .. }) => {
                    assert_eq!(status, 500);
                    assert_eq!(code, "internal");
                }
                other => panic!("expected Transport 500, got {other:?}"),
            }
        }
    )
}

/// A wagon whose methods name the fault server's paths.
#[wagon]
#[async_trait]
pub trait Fault: Send + Sync {
    async fn redirect(&self) -> Result<(), RpcError>;
    async fn bad_ok(&self) -> Result<(), RpcError>;
    async fn slow(&self) -> Result<(), RpcError>;
    async fn other(&self) -> Result<(), RpcError>;
}

#[test]
fn client_rejects_redirect_and_malformed_200_and_enforces_timeout() {
    in_child!(
        "client_rejects_redirect_and_malformed_200_and_enforces_timeout",
        &[],
        client_faults()
    )
}

async fn client_faults() {
    let hits = Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let hits_clone = Arc::clone(&hits);

    let fault_router = axum::Router::new().fallback(move |req: axum::extract::Request| {
        let hits_clone = Arc::clone(&hits_clone);
        async move {
            hits_clone.fetch_add(1, Ordering::SeqCst);
            match req.uri().path() {
                "/_caravan/rpc/Fault/redirect" => axum::response::Response::builder()
                    .status(StatusCode::TEMPORARY_REDIRECT)
                    .header("Location", "/_caravan/rpc/Fault/redirect")
                    .header(HEADER_WIRE_VERSION, "2")
                    .header("Content-Type", "application/json")
                    .body(Body::from(r#"{"ok":false,"error":{"code":"redirect","message":"moved"}}"#))
                    .unwrap(),
                "/_caravan/rpc/Fault/bad_ok" => axum::response::Response::builder()
                    .status(StatusCode::OK)
                    .header(HEADER_WIRE_VERSION, "2")
                    .header("Content-Type", "application/json")
                    .body(Body::from(r#"{"ok":null,"error":{"code":"Bad","message":"m"}}"#))
                    .unwrap(),
                "/_caravan/rpc/Fault/slow" => {
                    tokio::time::sleep(Duration::from_millis(500)).await;
                    axum::response::Response::builder()
                        .status(StatusCode::OK)
                        .header(HEADER_WIRE_VERSION, "2")
                        .header("Content-Type", "application/json")
                        .body(Body::from(r#"{"ok":true,"result":null}"#))
                        .unwrap()
                }
                _ => axum::response::Response::builder()
                    .status(StatusCode::NOT_FOUND)
                    .header(HEADER_WIRE_VERSION, "2")
                    .header("Content-Type", "application/json")
                    .body(Body::from(r#"{"ok":false,"error":{"code":"unknown-method","message":"nope"}}"#))
                    .unwrap(),
            }
        }
    });

    let port = spawn_router(fault_router).await;
    let base_url = format!("http://127.0.0.1:{port}");
    let fault = client_with::<dyn Fault>(ClientOptions::new().url(&base_url)).unwrap();

    // 307 redirect must NOT be followed (hits == 1) and maps to Transport(307).
    let err_307 = fault.redirect().await.unwrap_err();
    assert!(matches!(
        err_307,
        RpcError::Transport(RpcTransportError { status: 307, .. })
    ));
    assert_eq!(hits.load(Ordering::SeqCst), 1);

    // Malformed 200 envelope maps to Transport(200), never Remote.
    let err_bad = fault.bad_ok().await.unwrap_err();
    assert!(matches!(
        err_bad,
        RpcError::Transport(RpcTransportError { status: 200, .. })
    ));

    // Timeout maps to Transport with is_timeout == true and status == 0.
    let quick = client_with::<dyn Fault>(
        ClientOptions::new()
            .url(&base_url)
            .timeout(Duration::from_millis(80)),
    )
    .unwrap();
    let err_to = quick.slow().await.unwrap_err();
    match err_to {
        RpcError::Transport(t) => {
            assert_eq!(t.status, 0);
            assert!(t.is_timeout);
        }
        other => panic!("expected timeout transport error, got {other:?}"),
    }

    // 404 unknown-method maps to Contract(404).
    let err_404 = fault.other().await.unwrap_err();
    assert!(matches!(
        err_404,
        RpcError::Contract(RpcContractError {
            status: 404,
            ref code,
            ..
        }) if code == "unknown-method"
    ));
}

#[wagon]
pub trait SyncTracer: Send + Sync {
    fn trace_hop(&self, forward: bool) -> Result<(String, String), RpcError>;
}

/// Where the forwarding hop goes: this process's own mount, over the wire.
static DOWNSTREAM: OnceLock<String> = OnceLock::new();

struct SyncTracerImpl;

impl SyncTracer for SyncTracerImpl {
    fn trace_hop(&self, forward: bool) -> Result<(String, String), RpcError> {
        if forward {
            let url = DOWNSTREAM
                .get()
                .cloned()
                .ok_or_else(|| RpcError::Remote(RpcRemoteError::new("NoDownstream", "missing")))?;
            let client = client_with::<dyn SyncTracer>(ClientOptions::new().url(url))
                .map_err(|e| RpcError::Remote(RpcRemoteError::new("Client", e.to_string())))?;
            return client.trace_hop(false);
        }
        let tc = current_trace_context();
        Ok((tc.traceparent, tc.tracestate))
    }
}

/// Two wire hops: the caller to the mount, and the mount's provider to the
/// mount again through a client with an explicit address; the trace context
/// crosses both.
#[test]
fn sync_two_hop_trace_propagation_works() {
    in_child!(
        "sync_two_hop_trace_propagation_works",
        &[("CARAVAN_RPC_AUTH", "none")],
        two_hop_trace()
    )
}

async fn two_hop_trace() {
    provide::<dyn SyncTracer>(Arc::new(SyncTracerImpl));
    let mounted = Mount::new().interface::<dyn SyncTracer>().build().unwrap();
    let port = support::serve_routes(mounted.routes()).await;
    let base = format!("http://127.0.0.1:{port}");
    DOWNSTREAM.set(base.clone()).unwrap();

    let tc = TraceContext::new(
        "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
        "rojo=00f067aa0ba902b7",
    );
    let client = client_with::<dyn SyncTracer>(ClientOptions::new().url(base)).unwrap();
    let (tp, ts) = {
        let client = Arc::clone(&client);
        let tc = tc.clone();
        tokio::task::spawn_blocking(move || with_trace_context(tc, || client.trace_hop(true)))
            .await
            .unwrap()
            .unwrap()
    };
    assert_eq!(tp, tc.traceparent);
    assert_eq!(ts, tc.tracestate);

    // Also verify async task_local propagates into sync client when called inside async.
    let (tp2, ts2) = with_trace_context_async(tc.clone(), async move {
        client.trace_hop(true)
    })
    .await
    .unwrap();
    assert_eq!(tp2, tc.traceparent);
    assert_eq!(ts2, tc.tracestate);
}
