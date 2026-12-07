//! End-to-end Wire 2 HTTP tests: 8-step check order, streaming body unread
//! before Step 6, multi-interface `RpcRouter::merge`, readiness/draining,
//! timeouts, redirect non-replay, malformed 200 envelopes, panic recovery,
//! and 2-hop W3C trace propagation.

#![cfg(all(feature = "client", feature = "server"))]

use std::pin::Pin;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::task::{Context, Poll};
use std::time::Duration;

use axum::body::{Body, Bytes, HttpBody};
use axum::http::{Method, Request, StatusCode};
use http_body::Frame;
use serde_json::{Map, Value, json};
use tower::ServiceExt;

use caravan_rpc::codec::{
    CODE_BAD_REQUEST, CODE_INTERFACE_MISMATCH, CODE_PAYLOAD_TOO_LARGE, CODE_UNAUTHENTICATED,
    CODE_UNAVAILABLE, CODE_UNKNOWN_INTERFACE, CODE_UNKNOWN_METHOD, CODE_UNSUPPORTED_VERSION,
    HEADER_AUTHORIZATION, HEADER_INTERFACE, HEADER_WIRE_VERSION, WIRE_VERSION,
};
use caravan_rpc::dispatch::{DispatchOptions, dispatch_async_with_options, dispatch_sync};
use caravan_rpc::server::{AuthMode, ServerHandle};
use caravan_rpc::{
    RpcAuthError, RpcContractError, RpcError, RpcRemoteError, RpcTransportError, TraceContext,
    current_trace_context, wagon, with_trace_context, with_trace_context_async,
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

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn steps_1_through_5_never_poll_request_body() {
    let alpha: Arc<dyn AlphaSvc> = Arc::new(AlphaImpl);
    let (router, handle) = build_alpha_svc_rpc_router(alpha)
        .with_auth_mode(AuthMode::Bearer)
        .with_max_body_bytes(64)
        .into_axum_router_with_handle(Some("secret-token".to_string()));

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

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn multi_interface_router_merge_and_per_interface_tokens() {
    let alpha: Arc<dyn AlphaSvc> = Arc::new(AlphaImpl);
    let beta: Arc<dyn BetaSvc> = Arc::new(BetaImpl);

    let router = build_alpha_svc_rpc_router(alpha)
        .with_token("alpha-only-token")
        .merge(build_beta_svc_rpc_router(beta))
        .with_auth_mode(AuthMode::Bearer)
        .into_axum_router(Some("shared-token".to_string()));

    let port = spawn_router(router).await;
    let base_url = format!("http://127.0.0.1:{port}");

    // Alpha requires its per-interface token; shared token is rejected with 401.
    let alpha_wrong = AlphaSvcHttpClient::new(&base_url).with_token("shared-token");
    assert!(matches!(
        alpha_wrong.echo("hi".into()),
        Err(RpcError::Auth(RpcAuthError { status: 401, .. }))
    ));

    let alpha_ok = AlphaSvcHttpClient::new(&base_url).with_token("alpha-only-token");
    assert_eq!(alpha_ok.echo("hello".into()).unwrap(), "hello");

    // Beta uses the shared fallback token.
    let beta_ok = BetaSvcHttpClient::new(&base_url).with_token("shared-token");
    assert_eq!(beta_ok.tag().unwrap(), "beta");
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn health_probe_and_draining_leak_zero_names() {
    let alpha: Arc<dyn AlphaSvc> = Arc::new(AlphaImpl);
    let (router, handle): (axum::Router, ServerHandle) =
        build_alpha_svc_rpc_router(alpha).into_axum_router_with_handle(None);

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

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn server_panic_returns_500_internal_with_wire_headers() {
    let alpha: Arc<dyn AlphaSvc> = Arc::new(AlphaImpl);
    let port = spawn_router(build_alpha_svc_router(alpha)).await;
    let base_url = format!("http://127.0.0.1:{port}");

    let client = AlphaSvcHttpClient::new(base_url);
    let err = client.explode().expect_err("panic maps to transport 500");
    match err {
        RpcError::Transport(RpcTransportError { status, code, .. }) => {
            assert_eq!(status, 500);
            assert_eq!(code, "internal");
        }
        other => panic!("expected Transport 500, got {other:?}"),
    }
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn client_rejects_redirect_and_malformed_200_and_enforces_timeout() {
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
    let empty = Map::new();

    // 307 redirect must NOT be followed (hits == 1) and maps to Transport(307).
    let err_307 = dispatch_async_with_options(
        &base_url,
        "Fault",
        "redirect",
        &empty,
        &DispatchOptions::default(),
    )
    .await
    .unwrap_err();
    assert!(matches!(
        err_307,
        RpcError::Transport(RpcTransportError { status: 307, .. })
    ));
    assert_eq!(hits.load(Ordering::SeqCst), 1);

    // Malformed 200 envelope maps to Transport(200), never Remote.
    let err_bad = dispatch_async_with_options(
        &base_url,
        "Fault",
        "bad_ok",
        &empty,
        &DispatchOptions::default(),
    )
    .await
    .unwrap_err();
    assert!(matches!(
        err_bad,
        RpcError::Transport(RpcTransportError { status: 200, .. })
    ));

    // Timeout maps to Transport with is_timeout == true and status == 0.
    let err_to = dispatch_async_with_options(
        &base_url,
        "Fault",
        "slow",
        &empty,
        &DispatchOptions {
            timeout: Some(Duration::from_millis(80)),
            ..Default::default()
        },
    )
    .await
    .unwrap_err();
    match err_to {
        RpcError::Transport(t) => {
            assert_eq!(t.status, 0);
            assert!(t.is_timeout);
        }
        other => panic!("expected timeout transport error, got {other:?}"),
    }

    // 404 unknown-method maps to Contract(404).
    let err_404 = dispatch_sync(&base_url, "Fault", "other", &empty).unwrap_err();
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

struct SyncTracerImpl {
    downstream: Option<String>,
}

impl SyncTracer for SyncTracerImpl {
    fn trace_hop(&self, forward: bool) -> Result<(String, String), RpcError> {
        if forward {
            let url = self
                .downstream
                .clone()
                .ok_or_else(|| RpcError::Remote(RpcRemoteError::new("NoDownstream", "missing")))?;
            let client = SyncTracerHttpClient::new(url);
            return client.trace_hop(false);
        }
        let tc = current_trace_context();
        Ok((tc.traceparent, tc.tracestate))
    }
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn sync_two_hop_trace_propagation_works() {
    let downstream_port = spawn_router(build_sync_tracer_router(Arc::new(SyncTracerImpl {
        downstream: None,
    })))
    .await;
    let upstream_port = spawn_router(build_sync_tracer_router(Arc::new(SyncTracerImpl {
        downstream: Some(format!("http://127.0.0.1:{downstream_port}")),
    })))
    .await;

    let tc = TraceContext::new(
        "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
        "rojo=00f067aa0ba902b7",
    );
    let client = SyncTracerHttpClient::new(format!("http://127.0.0.1:{upstream_port}"));
    let (tp, ts) = with_trace_context(tc.clone(), || client.trace_hop(true)).unwrap();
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
