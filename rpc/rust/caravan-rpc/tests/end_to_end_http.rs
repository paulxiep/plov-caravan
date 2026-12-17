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
use std::sync::{Arc, Mutex, OnceLock};
use std::task::{Context, Poll};
use std::time::Duration;

use axum::body::{Body, Bytes, HttpBody};
use axum::http::{Method, Request, StatusCode};
use http_body::Frame;
use async_trait::async_trait;
use serde::{Deserialize, Serialize};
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
    TraceContext, WireShape, client_with, current_trace_context, provide, wagon,
    with_trace_context, with_trace_context_async,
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

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

/// A wagon declared with a description, at version `1.0.0`: its callers send
/// `Forest@1.0.0`, and its provider serves that.
#[wagon(description = "trybuild/descriptions/forest.interface.json")]
pub trait Forest: Send + Sync {
    fn grow(&self, root: Node) -> Result<Node, RpcError>;
}

struct Gardener;

impl Forest for Gardener {
    fn grow(&self, mut root: Node) -> Result<Node, RpcError> {
        root.children.push(Node {
            label: "new".to_string(),
            children: Vec::new(),
        });
        Ok(root)
    }
}

fn a_node() -> Node {
    Node {
        label: "root".to_string(),
        children: Vec::new(),
    }
}

mod shapes {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct A {
        name: String,
        b: Option<Box<inner::B>>,
    }

    mod inner {
        use caravan_rpc::WireShape;
        use serde::{Deserialize, Serialize};

        #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
        pub struct B {
            pub a: Vec<super::A>,
            pub leaf: Leaf,
            pub tag: String,
        }

        #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
        pub struct Leaf {
            pub weight: i64,
        }
    }

    pub fn sample() -> A {
        A {
            name: "outer".to_string(),
            b: None,
        }
    }
}

/// A second described wagon, with an asynchronous client.
#[wagon(description = "trybuild/descriptions/pairs.interface.json")]
#[async_trait]
pub trait Pairs: Send + Sync {
    async fn pair(&self, a: shapes::A) -> Result<shapes::A, RpcError>;
}

struct Matcher;

#[async_trait]
impl Pairs for Matcher {
    async fn pair(&self, a: shapes::A) -> Result<shapes::A, RpcError> {
        Ok(a)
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
    let v = match &body[..] {
        // A health check that passes: the one body that is not an envelope.
        br#"{"ok":true}"# => json!({ "ok": true }),
        body => support::answer(status, body),
    };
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
    provide::<dyn Forest>(Arc::new(Gardener));
    let mounted = Mount::new()
        .interface::<dyn AlphaSvc>()
        .interface::<dyn Forest>()
        .build()
        .unwrap();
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

    // Step 5 again, with the whole answer: a bare provider and a described one
    // (`Forest@1.0.0`) refuse a mismatch without reading the body.
    let described = "provider serves Forest@1.0.0";
    let step5: Vec<(&str, &str, Option<&str>, String)> = vec![
        (
            "bare-missing",
            "AlphaSvc",
            None,
            "missing X-Caravan-Rpc-Interface header; expected AlphaSvc".to_owned(),
        ),
        (
            "bare-with-version",
            "AlphaSvc",
            Some("AlphaSvc@1.0.0"),
            "expected X-Caravan-Rpc-Interface: AlphaSvc".to_owned(),
        ),
        (
            "bare-other-name",
            "AlphaSvc",
            Some("BetaSvc"),
            "expected X-Caravan-Rpc-Interface: AlphaSvc".to_owned(),
        ),
        (
            "described-missing",
            "Forest",
            None,
            format!("missing X-Caravan-Rpc-Interface header; {described}"),
        ),
        (
            "described-bare-name",
            "Forest",
            Some("Forest"),
            format!("interface mismatch: {described}"),
        ),
        (
            "described-other-name",
            "Forest",
            Some("Other@1.0.0"),
            format!("interface mismatch: {described}"),
        ),
        (
            "described-newer-minor",
            "Forest",
            Some("Forest@1.1.0"),
            format!("incompatible caller version 1.1.0; {described}"),
        ),
        (
            "described-other-major",
            "Forest",
            Some("Forest@2.0.0"),
            format!("incompatible caller version 2.0.0; {described}"),
        ),
        (
            "described-two-parts",
            "Forest",
            Some("Forest@1.0"),
            format!("caller version is not M.n.p; {described}"),
        ),
        (
            "described-leading-zero",
            "Forest",
            Some("Forest@01.0.0"),
            format!("caller version is not M.n.p; {described}"),
        ),
        (
            "described-past-the-bound",
            "Forest",
            Some("Forest@1.0.9007199254740992"),
            format!("caller version is not M.n.p; {described}"),
        ),
        (
            "described-second-identity",
            "Forest",
            Some("Forest@Forest@1.0.0"),
            format!("caller version is not M.n.p; {described}"),
        ),
    ];
    for (label, interface, header, message) in step5 {
        let polled = Arc::new(AtomicBool::new(false));
        let body = Body::new(SentinelBody {
            polled: Arc::clone(&polled),
            data: Some(Bytes::from(vec![b'x'; 1024])),
        });
        let mut builder = Request::builder()
            .method(Method::POST)
            .uri(format!("/_caravan/rpc/{interface}/{}", if interface == "Forest" { "grow" } else { "ping" }))
            .header("Content-Type", "application/json")
            .header(HEADER_WIRE_VERSION, "2")
            .header(HEADER_AUTHORIZATION, "Bearer secret-token");
        if let Some(header) = header {
            builder = builder.header(HEADER_INTERFACE, header);
        }
        let resp = router
            .clone()
            .oneshot(builder.body(body).expect("build req"))
            .await
            .expect("oneshot");
        let (status, _, payload) = read_response_json(resp).await;
        assert_eq!(status, 400, "{label}: status");
        assert_eq!(
            payload["error"]["code"].as_str(),
            Some(CODE_INTERFACE_MISMATCH),
            "{label}: code ({payload})"
        );
        assert_eq!(
            payload["error"]["message"].as_str(),
            Some(message.as_str()),
            "{label}: message"
        );
        assert!(
            !polled.load(Ordering::SeqCst),
            "{label}: body must NOT be polled before Step 6"
        );
    }

    // Step 6: oversized streaming body without Content-Length returns 413. The
    // positive control: the same request with a header the provider serves does
    // poll the body, for a bare provider and a described one.
    handle.set_draining(false);
    for (interface, method, header) in [
        ("AlphaSvc", "ping", "AlphaSvc"),
        ("Forest", "grow", "Forest@1.0.0"),
    ] {
        let polled = Arc::new(AtomicBool::new(false));
        let body = Body::new(SentinelBody {
            polled: Arc::clone(&polled),
            data: Some(Bytes::from(vec![b'a'; 128])),
        });
        let req = Request::builder()
            .method(Method::POST)
            .uri(format!("/_caravan/rpc/{interface}/{method}"))
            .header("Content-Type", "application/json")
            .header(HEADER_WIRE_VERSION, "2")
            .header(HEADER_AUTHORIZATION, "Bearer secret-token")
            .header(HEADER_INTERFACE, header)
            .body(body)
            .expect("build req");
        let resp = router.clone().oneshot(req).await.expect("oneshot");
        let (status, _, payload) = read_response_json(resp).await;
        assert_eq!(status, 413, "{interface}");
        assert_eq!(payload["error"]["code"].as_str(), Some(CODE_PAYLOAD_TOO_LARGE));
        assert!(polled.load(Ordering::SeqCst), "{interface}: control must poll");
    }
}

/// Every call a client makes carries the interface identity of its wagon:
/// `<Interface>@<version>` for a described wagon, the bare name for the rest,
/// on the blocking and the asynchronous path.
#[test]
fn a_caller_sends_its_wagons_identity_on_each_path() {
    in_child!(
        "a_caller_sends_its_wagons_identity_on_each_path",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            let seen: Arc<Mutex<Vec<(String, String)>>> = Arc::default();
            let recorder = {
                let seen = Arc::clone(&seen);
                axum::Router::new().fallback(move |req: axum::extract::Request| {
                    let seen = Arc::clone(&seen);
                    async move {
                        let path = req.uri().path().to_owned();
                        let header = req
                            .headers()
                            .get(HEADER_INTERFACE)
                            .and_then(|v| v.to_str().ok())
                            .unwrap_or("<none>")
                            .to_owned();
                        seen.lock().unwrap().push((path.clone(), header));
                        let body = match path.as_str() {
                            "/_caravan/rpc/Forest/grow" => {
                                r#"{"ok":true,"result":{"children":[],"label":"x"}}"#
                            }
                            "/_caravan/rpc/Pairs/pair" => {
                                r#"{"ok":true,"result":{"b":null,"name":"x"}}"#
                            }
                            "/_caravan/rpc/AlphaSvc/echo" => r#"{"ok":true,"result":"hi"}"#,
                            _ => r#"{"ok":true,"result":null}"#,
                        };
                        axum::response::Response::builder()
                            .status(StatusCode::OK)
                            .header(HEADER_WIRE_VERSION, "2")
                            .header("Content-Type", "application/json")
                            .body(Body::from(body))
                            .unwrap()
                    }
                })
            };
            let base = format!("http://127.0.0.1:{}", spawn_router(recorder).await);

            let forest = client_with::<dyn Forest>(ClientOptions::new().url(&base)).unwrap();
            forest.grow(a_node()).unwrap();
            let pairs = client_with::<dyn Pairs>(ClientOptions::new().url(&base)).unwrap();
            pairs.pair(shapes::sample()).await.unwrap();
            let alpha = client_with::<dyn AlphaSvc>(ClientOptions::new().url(&base)).unwrap();
            assert_eq!(alpha.echo("hi".into()).unwrap(), "hi");
            let fault = client_with::<dyn Fault>(ClientOptions::new().url(&base)).unwrap();
            fault.other().await.unwrap();

            let seen = seen.lock().unwrap().clone();
            let expected: Vec<(String, String)> = [
                ("/_caravan/rpc/Forest/grow", "Forest@1.0.0"),
                ("/_caravan/rpc/Pairs/pair", "Pairs@1.0.0"),
                ("/_caravan/rpc/AlphaSvc/echo", "AlphaSvc"),
                ("/_caravan/rpc/Fault/other", "Fault"),
            ]
            .into_iter()
            .map(|(p, h)| (p.to_owned(), h.to_owned()))
            .collect();
            assert_eq!(seen, expected);
        }
    )
}

/// What a described provider answers when the interface header is a word of
/// its own answer, or holds bytes that are not visible ASCII: the answers the
/// Go and Python providers give, and never the caller's text.
#[test]
fn a_described_provider_answers_odd_interface_headers_like_the_other_sdks() {
    in_child!(
        "a_described_provider_answers_odd_interface_headers_like_the_other_sdks",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            use tokio::io::{AsyncReadExt, AsyncWriteExt};

            provide::<dyn Forest>(Arc::new(Gardener));
            let mounted = Mount::new().interface::<dyn Forest>().build().unwrap();
            let port = support::serve_routes(mounted.routes()).await;
            let serves = "provider serves Forest@1.0.0";
            let cases: Vec<(&[u8], String)> = vec![
                (b"serves", "Forest@1.0.0".to_owned()),
                (b"mismatch:", "Forest@1.0.0".to_owned()),
                (b"\x80\xff", format!("interface mismatch: {serves}")),
                (b"\xc3\xa9", format!("interface mismatch: {serves}")),
                (b"Forest@1.0.0\x80", format!("caller version is not M.n.p; {serves}")),
                (b"Forest@1.\xe9.0", format!("caller version is not M.n.p; {serves}")),
                (b"Forest\t@1.0.0", format!("interface mismatch: {serves}")),
            ];
            for (value, message) in cases {
                let mut stream = tokio::net::TcpStream::connect(("127.0.0.1", port)).await.unwrap();
                let body = br#"{"args":{}}"#;
                let mut request = format!(
                    "POST /_caravan/rpc/Forest/grow HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\
                     Content-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\n\
                     Content-Length: {}\r\nX-Caravan-Rpc-Interface: ",
                    body.len()
                )
                .into_bytes();
                request.extend_from_slice(value);
                request.extend_from_slice(b"\r\n\r\n");
                request.extend_from_slice(body);
                stream.write_all(&request).await.unwrap();
                let mut answer = Vec::new();
                stream.read_to_end(&mut answer).await.unwrap();
                let text = String::from_utf8(answer).expect("UTF-8");
                let (head, payload) = text.split_once("\r\n\r\n").expect("a response");
                assert!(head.starts_with("HTTP/1.1 400"), "{value:?}: {head}");
                let payload = support::answer(400, payload.as_bytes());
                assert_eq!(
                    payload["error"]["code"].as_str(),
                    Some(CODE_INTERFACE_MISMATCH),
                    "{value:?}"
                );
                assert_eq!(payload["error"]["message"].as_str(), Some(message.as_str()), "{value:?}");
            }
        }
    )
}

/// A described caller and a described provider of the same wagon meet over a
/// real socket, blocking and asynchronous, and a call outside what the provider
/// serves is refused with the provider's identity.
#[test]
fn described_callers_and_providers_meet_over_the_wire() {
    in_child!(
        "described_callers_and_providers_meet_over_the_wire",
        &[("CARAVAN_RPC_AUTH", "none")],
        async {
            provide::<dyn Forest>(Arc::new(Gardener));
            provide::<dyn Pairs>(Arc::new(Matcher));
            let mounted = Mount::new()
                .interface::<dyn Forest>()
                .interface::<dyn Pairs>()
                .build()
                .unwrap();
            let port = support::serve_routes(mounted.routes()).await;
            let base = format!("http://127.0.0.1:{port}");

            let forest = client_with::<dyn Forest>(ClientOptions::new().url(&base)).unwrap();
            let grown = forest.grow(a_node()).unwrap();
            assert_eq!(grown.children.len(), 1);
            let pairs = client_with::<dyn Pairs>(ClientOptions::new().url(&base)).unwrap();
            assert_eq!(pairs.pair(shapes::sample()).await.unwrap(), shapes::sample());

            // A caller of a newer minor, sent by hand, is refused.
            let http = reqwest::Client::new();
            let refused = http
                .post(format!("{base}/_caravan/rpc/Forest/grow"))
                .header("Content-Type", "application/json")
                .header(HEADER_WIRE_VERSION, "2")
                .header(HEADER_INTERFACE, "Forest@1.1.0")
                .body(r#"{"args":{}}"#)
                .send()
                .await
                .unwrap();
            assert_eq!(refused.status().as_u16(), 400);
            let payload = support::answer(400, &refused.bytes().await.unwrap());
            assert_eq!(payload["error"]["code"].as_str(), Some(CODE_INTERFACE_MISMATCH));
            assert_eq!(
                payload["error"]["message"].as_str(),
                Some("incompatible caller version 1.1.0; provider serves Forest@1.0.0")
            );
        }
    )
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
