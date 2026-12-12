//! The start-up contract's runtime behavior (`wire/startup-v2.md`), through the
//! public API. Each test that needs settings runs in a fresh process, since the
//! settings are read once per process.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::alloc::{GlobalAlloc, Layout, System};
use std::sync::atomic::{AtomicIsize, Ordering};
use std::sync::{Arc, LazyLock};
use std::time::Duration;

use async_trait::async_trait;
use caravan_rpc::function::FunctionAdapter;
use caravan_rpc::mount::Mount;
use caravan_rpc::{
    ClientError, ClientOptions, RpcError, Serve, ServingHandle, client, client_with, provide,
    wagon,
};
use tokio::sync::{mpsc, watch};
use tower::ServiceExt;

/// The system allocator, counting the bytes this process holds now: a
/// process-wide quantity that any cache, whatever it keys on, grows.
struct Counting;

static HELD_BYTES: AtomicIsize = AtomicIsize::new(0);

unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        let p = unsafe { System.alloc(layout) };
        if !p.is_null() {
            HELD_BYTES.fetch_add(layout.size() as isize, Ordering::SeqCst);
        }
        p
    }

    unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
        let p = unsafe { System.alloc_zeroed(layout) };
        if !p.is_null() {
            HELD_BYTES.fetch_add(layout.size() as isize, Ordering::SeqCst);
        }
        p
    }

    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        unsafe { System.dealloc(ptr, layout) };
        HELD_BYTES.fetch_sub(layout.size() as isize, Ordering::SeqCst);
    }

    unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, new_size: usize) -> *mut u8 {
        let p = unsafe { System.realloc(ptr, layout, new_size) };
        if !p.is_null() {
            HELD_BYTES.fetch_add(new_size as isize - layout.size() as isize, Ordering::SeqCst);
        }
        p
    }
}

#[global_allocator]
static ALLOCATOR: Counting = Counting;

#[wagon]
trait Alpha: Send + Sync {
    fn origin(&self) -> Result<String, RpcError>;
}

#[wagon]
#[async_trait]
trait AsyncAlpha: Send + Sync {
    async fn origin(&self) -> Result<String, RpcError>;
}

#[wagon]
trait Beta: Send + Sync {
    fn origin(&self) -> Result<String, RpcError>;
}

#[wagon]
#[async_trait]
trait Holder: Send + Sync {
    async fn hold(&self) -> Result<String, RpcError>;
}

#[wagon(local)]
#[allow(dead_code)]
trait Ledger: Send + Sync {
    fn balance(&self) -> i64;
}

struct Named(&'static str);

impl Alpha for Named {
    fn origin(&self) -> Result<String, RpcError> {
        Ok(self.0.to_string())
    }
}

#[async_trait]
impl AsyncAlpha for Named {
    async fn origin(&self) -> Result<String, RpcError> {
        Ok(self.0.to_string())
    }
}

impl Beta for Named {
    fn origin(&self) -> Result<String, RpcError> {
        Ok(self.0.to_string())
    }
}

struct LedgerImpl;

impl Ledger for LedgerImpl {
    fn balance(&self) -> i64 {
        0
    }
}

static ENTERED: LazyLock<watch::Sender<bool>> = LazyLock::new(|| watch::channel(false).0);
static RELEASE: LazyLock<watch::Sender<bool>> = LazyLock::new(|| watch::channel(false).0);

struct HolderImpl;

#[async_trait]
impl Holder for HolderImpl {
    async fn hold(&self) -> Result<String, RpcError> {
        ENTERED.send_replace(true);
        let _ = RELEASE.subscribe().wait_for(|v| *v).await;
        Ok("held".to_string())
    }
}

fn env_port(name: &str) -> u16 {
    std::env::var(name).unwrap().parse().unwrap()
}

/// The peer process: it serves Alpha, AsyncAlpha and Beta, each answering
/// `remote-<interface>`, on its `PORT`. As an ordinary test it does nothing.
#[test]
fn peer_process() {
    if !support::child("peer_process") {
        return;
    }
    provide::<dyn Alpha>(Arc::new(Named("remote-alpha")));
    provide::<dyn AsyncAlpha>(Arc::new(Named("remote-async-alpha")));
    provide::<dyn Beta>(Arc::new(Named("remote-beta")));
    support::runtime()
        .block_on(
            Serve::new()
                .interface::<dyn Alpha>()
                .interface::<dyn AsyncAlpha>()
                .interface::<dyn Beta>()
                .host("127.0.0.1")
                .run(),
        )
        .unwrap();
}

/// A separate process on `port` that answers `remote-<interface>` for Alpha,
/// AsyncAlpha and Beta, until the returned guard is dropped.
fn start_peer(port: u16) -> support::Peer {
    support::start_peer("peer_process", port, &[("CARAVAN_RPC_AUTH", "none")])
}

/// Serve in code on a free port in the background; returns its handle once ready.
async fn serve_in_background(serve: Serve) -> (ServingHandle, tokio::task::JoinHandle<()>) {
    let (tx, mut rx) = mpsc::unbounded_channel();
    let task = tokio::spawn(async move {
        serve
            .port(0)
            .host("127.0.0.1")
            .before_ready(move |handle| async move {
                let _ = tx.send(handle);
            })
            .run()
            .await
            .unwrap();
    });
    let handle = rx.recv().await.unwrap();
    let url = format!("http://127.0.0.1:{}/_caravan/health", handle.port());
    for _ in 0..200 {
        if reqwest::get(&url).await.is_ok_and(|r| r.status() == 200) {
            return (handle, task);
        }
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    panic!("server never became ready");
}

/// Active serving set (spec §8): once serving begins it is authoritative over
/// the role, counted per owner, and every client follows it at each call.
#[test]
fn clients_follow_the_active_serving_set_at_each_call() {
    if support::child("clients_follow_the_active_serving_set_at_each_call") {
        support::runtime().block_on(async {
            let _peer = start_peer(env_port("TEST_PEER_PORT"));
            provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
            provide::<dyn AsyncAlpha>(Arc::new(Named("local-async-alpha")));
            provide::<dyn Beta>(Arc::new(Named("local-beta")));

            // Built before serving begins: the role says Beta is served here.
            let alpha = client::<dyn Alpha>();
            let async_alpha = client::<dyn AsyncAlpha>();
            let beta = client::<dyn Beta>();
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");
            assert_eq!(async_alpha.origin().await.unwrap(), "remote-async-alpha");
            assert_eq!(beta.origin().unwrap(), "local-beta");

            // A mount of Alpha begins serving: the active set, not the role, decides.
            let first = Mount::new()
                .interface::<dyn Alpha>()
                .interface::<dyn AsyncAlpha>()
                .build()
                .unwrap();
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            assert_eq!(async_alpha.origin().await.unwrap(), "local-async-alpha");
            assert_eq!(beta.origin().unwrap(), "remote-beta");
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "local-alpha");
            assert_eq!(client::<dyn Beta>().origin().unwrap(), "remote-beta");

            // Two owners: the first one gone keeps Alpha local.
            let second = Mount::new().interface::<dyn Alpha>().build().unwrap();
            drop(first);
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            assert_eq!(async_alpha.origin().await.unwrap(), "remote-async-alpha");

            // The last owner gone: saved and new clients reach the peer again.
            drop(second);
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "remote-alpha");
            assert_eq!(beta.origin().unwrap(), "remote-beta");
            assert_eq!(caravan_rpc::startup::__serving_now(), Some(vec![]));
        });
        return;
    }
    let port = support::free_port();
    let p = port.to_string();
    let out = support::spawn(
        "clients_follow_the_active_serving_set_at_each_call",
        &[
            ("CARAVAN_RPC_ROLE", "serve:Beta"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_PEER_ALPHA", &format!("http://127.0.0.1:{port}")),
            ("CARAVAN_RPC_PEER_ASYNC_ALPHA", &format!("http://127.0.0.1:{port}")),
            ("CARAVAN_RPC_PEER_BETA", &format!("http://127.0.0.1:{port}")),
            ("TEST_PEER_PORT", &p),
        ],
    );
    support::assert_exit(&out, 0);
}

/// A listener's interfaces are released when it stops; a client saved before
/// it started, and one built after it stopped, follow the change.
#[test]
fn a_stopped_listener_releases_its_interfaces() {
    if support::child("a_stopped_listener_releases_its_interfaces") {
        support::runtime().block_on(async {
            let _peer = start_peer(env_port("TEST_PEER_PORT"));
            provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
            let alpha = client::<dyn Alpha>();
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");

            let (handle, task) = serve_in_background(Serve::new().interface::<dyn Alpha>()).await;
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            handle.drain();
            task.await.unwrap();
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "remote-alpha");
        });
        return;
    }
    let port = support::free_port();
    let out = support::spawn(
        "a_stopped_listener_releases_its_interfaces",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_PEER_ALPHA", &format!("http://127.0.0.1:{port}")),
            ("TEST_PEER_PORT", &port.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// `client()`, then the environment changes and the provider is
/// registered, then serving: the provider is served under the original settings.
#[test]
fn client_then_environment_then_provide_then_serve() {
    if support::child("client_then_environment_then_provide_then_serve") {
        support::runtime().block_on(async {
            let _peer = start_peer(env_port("TEST_PEER_PORT"));
            let first_port = env_port("PORT");
            // Nothing is provided yet: plain client() still returns the call-time
            // client (role: served here); the missing provider is reported when
            // a method is called.
            let alpha = client::<dyn Alpha>();
            match alpha.origin() {
                Err(RpcError::Transport(e)) => {
                    assert!(e.to_string().contains("no impl registered for Alpha"), "{e}")
                }
                other => panic!("expected the missing provider, got {other:?}"),
            }
            assert_eq!(client::<dyn Beta>().origin().unwrap(), "remote-beta");

            for (name, value) in [
                ("CARAVAN_RPC_AUTH", "none"),
                ("CARAVAN_RPC_TOKEN_ALPHA", ""),
                ("CARAVAN_RPC_PEER_BETA", ""),
                ("CARAVAN_RPC_SHARED_SECRET", "second"),
                ("PORT", "1"),
            ] {
                unsafe { std::env::set_var(name, value) };
            }
            provide::<dyn Alpha>(Arc::new(Named("late-alpha")));
            assert_eq!(alpha.origin().unwrap(), "late-alpha");

            let (tx, mut rx) = mpsc::unbounded_channel();
            let task = tokio::spawn(async move {
                Serve::new()
                    .before_ready(move |h| async move {
                        let _ = tx.send(h);
                    })
                    .run()
                    .await
                    .unwrap();
            });
            let handle = rx.recv().await.unwrap();
            assert_eq!(handle.port(), first_port, "bound from the original PORT");
            let url = format!("http://127.0.0.1:{first_port}");
            let call = |token: &'static str| {
                let url = url.clone();
                async move {
                    reqwest::Client::new()
                        .post(format!("{url}/_caravan/rpc/Alpha/origin"))
                        .header("X-Caravan-Rpc-Version", "2")
                        .header("X-Caravan-Rpc-Interface", "Alpha")
                        .header("Content-Type", "application/json")
                        .header("Authorization", format!("Bearer {token}"))
                        .body(r#"{"args":{}}"#)
                        .send()
                        .await
                        .unwrap()
                }
            };
            // Bearer with the original per-interface token; the later values are unseen.
            let mut ok = None;
            for _ in 0..200 {
                let r = call("first").await;
                if r.status() == 200 {
                    ok = Some(r.text().await.unwrap());
                    break;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
            assert_eq!(ok.as_deref(), Some(r#"{"ok":true,"result":"late-alpha"}"#));
            assert_eq!(call("second").await.status(), 401);
            assert_eq!(client::<dyn Beta>().origin().unwrap(), "remote-beta");
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let peer = support::free_port();
    let port = support::free_port();
    let out = support::spawn(
        "client_then_environment_then_provide_then_serve",
        &[
            ("CARAVAN_RPC_ROLE", "serve:Alpha"),
            ("CARAVAN_RPC_TOKEN_ALPHA", "first"),
            ("CARAVAN_RPC_PEER_BETA", &format!("http://127.0.0.1:{peer}")),
            ("PORT", &port.to_string()),
            ("TEST_PEER_PORT", &peer.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// Spec §5 "Providers": a served route and a local client call the provider
/// registered when the call is made, through a function handler and through a
/// standalone listener that is already running.
#[test]
fn providers_are_bound_at_call_time() {
    if support::child("providers_are_bound_at_call_time") {
        support::runtime().block_on(async {
            provide::<dyn Alpha>(Arc::new(Named("a")));
            let handler = FunctionAdapter::new().interface::<dyn Alpha>().build().unwrap();
            let saved = client::<dyn Alpha>();
            assert_eq!(rpc(handler.router(), "Alpha").await, (200, r#"{"ok":true,"result":"a"}"#.into()));
            assert_eq!(saved.origin().unwrap(), "a");
            provide::<dyn Alpha>(Arc::new(Named("b")));
            assert_eq!(rpc(handler.router(), "Alpha").await, (200, r#"{"ok":true,"result":"b"}"#.into()));
            assert_eq!(saved.origin().unwrap(), "b");

            let (handle, task) = serve_in_background(Serve::new().interface::<dyn Alpha>()).await;
            let url = format!("http://127.0.0.1:{}/_caravan/rpc/Alpha/origin", handle.port());
            let post = || {
                reqwest::Client::new()
                    .post(&url)
                    .header("X-Caravan-Rpc-Version", "2")
                    .header("X-Caravan-Rpc-Interface", "Alpha")
                    .header("Content-Type", "application/json")
                    .body(r#"{"args":{}}"#)
                    .send()
            };
            assert_eq!(post().await.unwrap().text().await.unwrap(), r#"{"ok":true,"result":"b"}"#);
            provide::<dyn Alpha>(Arc::new(Named("c")));
            assert_eq!(post().await.unwrap().text().await.unwrap(), r#"{"ok":true,"result":"c"}"#);
            assert_eq!(saved.origin().unwrap(), "c");
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let out = support::spawn(
        "providers_are_bound_at_call_time",
        &[("CARAVAN_RPC_AUTH", "none")],
    );
    support::assert_exit(&out, 0);
}

async fn rpc(router: axum::Router, interface: &str) -> (u16, String) {
    let req = axum::http::Request::post(format!("/_caravan/rpc/{interface}/origin"))
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", interface)
        .header("Content-Type", "application/json")
        .body(axum::body::Body::from(r#"{"args":{}}"#))
        .unwrap();
    let resp = router.oneshot(req).await.unwrap();
    let status = resp.status().as_u16();
    let body = axum::body::to_bytes(resp.into_body(), usize::MAX).await.unwrap();
    (status, String::from_utf8(body.to_vec()).unwrap())
}

/// A handler for Alpha serves and owns Alpha only, while it is alive; its
/// ownership ends exactly once, and other owners keep Alpha served.
#[test]
fn a_function_handler_owns_its_interface_while_alive() {
    if support::child("a_function_handler_owns_its_interface_while_alive") {
        support::runtime().block_on(async {
            let _peer = start_peer(env_port("TEST_PEER_PORT"));
            provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
            provide::<dyn Beta>(Arc::new(Named("local-beta")));
            let alpha = client::<dyn Alpha>();
            let beta = client::<dyn Beta>();
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");

            let handler = FunctionAdapter::new().interface::<dyn Alpha>().build().unwrap();
            assert_eq!(handler.served(), ["Alpha".to_string()]);
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            assert_eq!(beta.origin().unwrap(), "remote-beta");
            let (status, body) = rpc(handler.router(), "Beta").await;
            assert_eq!(status, 404);
            assert!(body.contains("unknown-interface"), "{body}");

            // The router it handed out keeps the ownership alive.
            let router = handler.router();
            drop(handler);
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            drop(router);
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "remote-alpha");

            // Counted per owner: each handler releases its ownership once.
            // (A release from before a reset of the serving state is covered
            // by the crate's own unit test: the reset is not in ordinary builds.)
            let first = FunctionAdapter::new().interface::<dyn Alpha>().build().unwrap();
            let second = FunctionAdapter::new().interface::<dyn Alpha>().build().unwrap();
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            drop(first);
            assert_eq!(alpha.origin().unwrap(), "local-alpha");
            assert_eq!(caravan_rpc::startup::__serving_now(), Some(vec!["Alpha".to_string()]));
            drop(second);
            assert_eq!(alpha.origin().unwrap(), "remote-alpha");
        });
        return;
    }
    let port = support::free_port();
    let out = support::spawn(
        "a_function_handler_owns_its_interface_while_alive",
        &[
            ("CARAVAN_RPC_AUTH", "none"),
            ("CARAVAN_RPC_PEER_ALPHA", &format!("http://127.0.0.1:{port}")),
            ("CARAVAN_RPC_PEER_BETA", &format!("http://127.0.0.1:{port}")),
            ("TEST_PEER_PORT", &port.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// Building the function-adapter factory, or linking it, reads nothing: the
/// first client call reads the settings, after the environment changed.
#[test]
fn the_function_adapter_factory_reads_nothing() {
    if support::child("the_function_adapter_factory_reads_nothing") {
        support::runtime().block_on(async {
            let port = env_port("TEST_PEER_PORT");
            let _factory = FunctionAdapter::new().interface::<dyn Alpha>().max_body_bytes(10);
            unsafe {
                std::env::set_var("CARAVAN_RPC_PEER_ALPHA", format!("http://127.0.0.1:{port}"))
            };
            let _peer = start_peer(port);
            provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "remote-alpha");
        });
        return;
    }
    let port = support::free_port();
    let out = support::spawn(
        "the_function_adapter_factory_reads_nothing",
        &[("TEST_PEER_PORT", &port.to_string())],
    );
    support::assert_exit(&out, 0);
}

/// Building a function handler reads the settings, like every other entry: a
/// later change to the environment is not seen.
#[test]
fn a_function_handler_reads_the_settings_once() {
    if support::child("a_function_handler_reads_the_settings_once") {
        support::runtime().block_on(async {
            let port = env_port("TEST_PEER_PORT");
            provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
            drop(FunctionAdapter::new().interface::<dyn Alpha>().build().unwrap());
            unsafe {
                std::env::set_var("CARAVAN_RPC_PEER_ALPHA", format!("http://127.0.0.1:{port}"))
            };
            assert_eq!(client::<dyn Alpha>().origin().unwrap(), "local-alpha");
        });
        return;
    }
    let port = support::free_port();
    let out = support::spawn(
        "a_function_handler_reads_the_settings_once",
        &[("CARAVAN_RPC_AUTH", "none"), ("TEST_PEER_PORT", &port.to_string())],
    );
    support::assert_exit(&out, 0);
}

/// Creating and dropping many clients leaves nothing behind: each client keeps
/// its own decision, and no process-wide cache grows. The bytes the process
/// holds are counted by this test binary's allocator, so a cache keyed on
/// anything (the interface, the options, the callee) would show up.
#[test]
fn client_decisions_are_not_cached_process_wide() {
    if support::child("client_decisions_are_not_cached_process_wide") {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        // Distinct explicit arguments for every client: timeouts and tokens
        // (called, in process) and base addresses (split, not called).
        let churn = |from: u64, count: u64| {
            for i in from..from + count {
                let options = match i % 3 {
                    0 => ClientOptions::new().timeout(Duration::from_millis(1 + i)),
                    1 => ClientOptions::new().token(format!("token-{i}")),
                    _ => ClientOptions::new()
                        .url(format!("http://client-{i}.invalid:{}", 1 + i % 65535))
                        .token(format!("token-{i}")),
                };
                let split = options.url.is_some();
                let c = client_with::<dyn Alpha>(options).unwrap();
                if !split {
                    assert_eq!(c.origin().unwrap(), "local-alpha");
                }
            }
        };
        churn(0, 1_000); // first use: settings, registries, lazy statics
        let before = HELD_BYTES.load(Ordering::SeqCst);
        churn(1_000, 20_000);
        let grown = HELD_BYTES.load(Ordering::SeqCst) - before;
        println!("held bytes grew by {grown} over 20000 clients");
        assert!(
            grown < 16 * 1024,
            "20000 clients left {grown} bytes behind: something process-wide keeps them"
        );
        return;
    }
    let out = support::spawn("client_decisions_are_not_cached_process_wide", &[]);
    support::assert_exit(&out, 0);
}

/// A local-only wagon is never split: settings that split it refuse its
/// client (no silent fallback to the provider), and serving it is refused.
#[test]
fn a_local_only_wagon_is_refused_as_caller() {
    if support::child("a_local_only_wagon_is_refused_as_caller") {
        provide::<dyn Ledger>(Arc::new(LedgerImpl));
        match client_with::<dyn Ledger>(ClientOptions::new()) {
            Err(ClientError::Refused(r)) => {
                assert_eq!(r.line(), "caravan-rpc: refused: local-only: Ledger")
            }
            other => panic!("expected a refusal, got {:?}", other.map(|_| ())),
        }
        let panicked = std::panic::catch_unwind(|| client::<dyn Ledger>()).map(|_| ()).unwrap_err();
        let message = panicked.downcast_ref::<String>().unwrap();
        assert_eq!(message, "caravan-rpc: refused: local-only: Ledger");
        return;
    }
    let out = support::spawn(
        "a_local_only_wagon_is_refused_as_caller",
        &[("CARAVAN_RPC_PEER_LEDGER", "http://127.0.0.1:9")],
    );
    support::assert_exit(&out, 0);
}

#[test]
fn a_local_only_wagon_is_refused_as_server() {
    if support::child("a_local_only_wagon_is_refused_as_server") {
        provide::<dyn Ledger>(Arc::new(LedgerImpl));
        let refusal = Mount::new()
            .interface::<dyn Ledger>()
            .build()
            .unwrap_err()
            .refusal()
            .cloned()
            .expect("a start-up refusal");
        assert_eq!(refusal.line(), "caravan-rpc: refused: local-only: Ledger");
        support::runtime().block_on(Serve::new().interface::<dyn Ledger>().port(0).run()).unwrap();
        unreachable!("a refusal exits");
    }
    let out = support::spawn(
        "a_local_only_wagon_is_refused_as_server",
        &[("CARAVAN_RPC_SHARED_SECRET", "s")],
    );
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: local-only: Ledger"]
    );
}

/// A bracketed IPv6 bind address is validated whether it wins or loses to
/// `PORT`: malformed, it refuses before any socket opens.
#[test]
fn a_malformed_ipv6_bind_addr_is_refused_when_port_wins() {
    if support::child("a_malformed_ipv6_bind_addr_is_refused_when_port_wins") {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        support::runtime().block_on(Serve::new().interface::<dyn Alpha>().run()).unwrap();
        unreachable!("a refusal exits");
    }
    let port = support::free_port();
    let out = support::spawn(
        "a_malformed_ipv6_bind_addr_is_refused_when_port_wins",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("PORT", &port.to_string()),
            ("CARAVAN_RPC_BIND_ADDR", "[:::]:9"),
        ],
    );
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: bind-invalid: CARAVAN_RPC_BIND_ADDR"]
    );
}

/// The existing entry point keeps working: `run_or_serve` with `peer-<I>` serves
/// `<I>` through the same path, and a stop signal drains to exit 0.
#[test]
fn run_or_serve_serves_the_peer_alias() {
    if support::child("run_or_serve_serves_the_peer_alias") {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        call_then_stop(env_port("PORT"));
        let result = support::runtime().block_on(caravan_rpc::run_or_serve(|| async {
            panic!("a serving role never runs main")
        }));
        unreachable!("serving exits: {result:?}");
    }
    let port = support::free_port();
    let out = support::spawn(
        "run_or_serve_serves_the_peer_alias",
        &[
            ("CARAVAN_RPC_ROLE", "peer-Alpha"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("PORT", &port.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
    assert!(
        String::from_utf8_lossy(&out.stdout).contains(r#"served: {"ok":true,"result":"local-alpha"}"#),
        "{}",
        String::from_utf8_lossy(&out.stdout)
    );
}

/// From another thread: call `Alpha.origin` on `port` until it is served,
/// print the answer, then stop this process with `SIGTERM`.
fn call_then_stop(port: u16) {
    std::thread::spawn(move || {
        let http = reqwest::blocking::Client::new();
        for _ in 0..500 {
            let r = http
                .post(format!("http://127.0.0.1:{port}/_caravan/rpc/Alpha/origin"))
                .header("X-Caravan-Rpc-Version", "2")
                .header("X-Caravan-Rpc-Interface", "Alpha")
                .header("Content-Type", "application/json")
                .header("Authorization", "Bearer s")
                .body(r#"{"args":{}}"#)
                .send();
            if let Ok(r) = r
                && r.status() == 200
            {
                println!("served: {}", r.text().unwrap());
                signal_self("TERM");
                return;
            }
            std::thread::sleep(Duration::from_millis(10));
        }
    });
}

fn signal_self(signal: &str) {
    let status = std::process::Command::new("kill")
        .args([format!("-{signal}"), std::process::id().to_string()])
        .status()
        .unwrap();
    assert!(status.success());
}

/// Under `main+serve`, `main` returning begins the drain. The held call comes
/// from the parent process ([`run_with_a_held_call`]); `main` returns once it
/// is held. With `release` false no signal comes before the held call is
/// released; otherwise the signals listed are sent once health reports the
/// drain, and then the held call is released.
fn main_returns_with_a_held_call(signals: &'static [&'static str], release: bool) {
    provide::<dyn Holder>(Arc::new(HolderImpl));
    let addr = std::env::var("CARAVAN_RPC_BIND_ADDR").unwrap();
    let main = move || async move {
        let url = format!("http://{addr}");
        let _ = ENTERED.subscribe().wait_for(|v| *v).await;
        std::thread::spawn(move || {
            let http = reqwest::blocking::Client::new();
            loop {
                let r = http.get(format!("{url}/_caravan/health")).send();
                if r.is_ok_and(|r| r.status() == 503) {
                    break;
                }
                std::thread::sleep(Duration::from_millis(5));
            }
            for signal in signals {
                signal_self(signal);
                std::thread::sleep(Duration::from_millis(300));
            }
            if release {
                RELEASE.send_replace(true);
            }
        });
        Ok::<(), RpcError>(())
    };
    let result = support::runtime().block_on(caravan_rpc::run(main));
    unreachable!("main+serve exits: {result:?}");
}

/// Run `test` as a `main+serve:Holder` child and make the held call to it from
/// this process once it is ready: the child's output, and the held call's
/// status and body as this process received them.
fn run_with_a_held_call(test: &str) -> (std::process::Output, Result<(u16, String), String>) {
    let addr = format!("127.0.0.1:{}", support::free_port());
    let child = support::command(
        test,
        &[
            ("CARAVAN_RPC_ROLE", "main+serve:Holder"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_BIND_ADDR", &addr),
        ],
    )
    .stdin(std::process::Stdio::null())
    .stdout(std::process::Stdio::piped())
    .stderr(std::process::Stdio::piped())
    .spawn()
    .expect("run the test binary again");
    let held = std::thread::spawn(move || {
        let http = reqwest::blocking::Client::builder()
            .timeout(Duration::from_secs(30))
            .build()
            .unwrap();
        let ready = (0..1000).any(|_| {
            let up = http
                .get(format!("http://{addr}/_caravan/health"))
                .send()
                .is_ok_and(|r| r.status() == 200);
            if !up {
                std::thread::sleep(Duration::from_millis(10));
            }
            up
        });
        if !ready {
            return Err("the child never became ready".to_string());
        }
        let response = http
            .post(format!("http://{addr}/_caravan/rpc/Holder/hold"))
            .header("X-Caravan-Rpc-Version", "2")
            .header("X-Caravan-Rpc-Interface", "Holder")
            .header("Content-Type", "application/json")
            .header("Authorization", "Bearer s")
            .body(r#"{"args":{}}"#)
            .send()
            .map_err(|e| e.to_string())?;
        let status = response.status().as_u16();
        Ok((status, response.text().map_err(|e| e.to_string())?))
    });
    let out = child.wait_with_output().expect("wait for the child");
    (out, held.join().expect("the held call's thread"))
}

/// Delivered signals are counted apart from the drain: a first signal during
/// a drain that `main` returning began lets the held call finish with `200`;
/// exit 0.
#[test]
fn a_signal_during_a_drain_main_began_is_the_first() {
    if support::child("a_signal_during_a_drain_main_began_is_the_first") {
        main_returns_with_a_held_call(&["TERM"], true);
    }
    let (out, held) = run_with_a_held_call("a_signal_during_a_drain_main_began_is_the_first");
    support::assert_exit(&out, 0);
    assert_eq!(held, Ok((200, r#"{"ok":true,"result":"held"}"#.to_string())));
}

/// The second delivered signal exits at once with 128 plus its number.
#[test]
fn the_second_delivered_signal_exits_at_once() {
    if support::child("the_second_delivered_signal_exits_at_once") {
        main_returns_with_a_held_call(&["TERM", "INT"], false);
    }
    let (out, held) = run_with_a_held_call("the_second_delivered_signal_exits_at_once");
    support::assert_exit(&out, 130);
    assert!(held.is_err(), "the held call never completes: {held:?}");
}

/// `run` is a process entry whatever the environment says: with a function
/// platform's runtime variable set, a `serve:` role still binds `PORT`.
#[test]
fn run_never_takes_the_function_runtime_from_the_environment() {
    if support::child("run_never_takes_the_function_runtime_from_the_environment") {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        call_then_stop(env_port("PORT"));
        let result = support::runtime().block_on(caravan_rpc::run(|| async {
            panic!("a serving role never runs main");
            #[allow(unreachable_code)]
            Ok::<(), RpcError>(())
        }));
        unreachable!("serving exits: {result:?}");
    }
    let port = support::free_port();
    let out = support::spawn(
        "run_never_takes_the_function_runtime_from_the_environment",
        &[
            ("CARAVAN_RPC_ROLE", "serve:Alpha"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("PORT", &port.to_string()),
            ("AWS_LAMBDA_RUNTIME_API", "127.0.0.1:9"),
        ],
    );
    support::assert_exit(&out, 0);
    assert!(
        String::from_utf8_lossy(&out.stdout).contains(r#"served: {"ok":true,"result":"local-alpha"}"#),
        "{}",
        String::from_utf8_lossy(&out.stdout)
    );
}

/// `run_or_serve`'s function-runtime rule is for `serve:` and `peer-` roles
/// only: under `main+serve:` it takes the process path and `main` runs.
#[test]
fn run_or_serve_runs_main_under_main_serve_on_a_function_platform() {
    if support::child("run_or_serve_runs_main_under_main_serve_on_a_function_platform") {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        let result = support::runtime().block_on(caravan_rpc::run_or_serve(|| async {
            println!("main ran");
            Ok(())
        }));
        unreachable!("main+serve exits: {result:?}");
    }
    let port = support::free_port();
    let out = support::spawn(
        "run_or_serve_runs_main_under_main_serve_on_a_function_platform",
        &[
            ("CARAVAN_RPC_ROLE", "main+serve:Alpha"),
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_BIND_ADDR", &format!("127.0.0.1:{port}")),
            ("AWS_LAMBDA_RUNTIME_API", "127.0.0.1:9"),
        ],
    );
    support::assert_exit(&out, 0);
    assert!(
        String::from_utf8_lossy(&out.stdout).contains("main ran"),
        "{}",
        String::from_utf8_lossy(&out.stdout)
    );
}

/// A known setting whose value is not valid UTF-8 is refused as that
/// setting's invalid value, never skipped; an unknown one is ignored.
#[cfg(unix)]
#[test]
fn a_known_setting_that_is_not_utf8_is_refused_as_invalid() {
    const TEST: &str = "a_known_setting_that_is_not_utf8_is_refused_as_invalid";
    if support::child(TEST) {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        support::runtime().block_on(async {
            let (handle, task) = serve_in_background(Serve::new().interface::<dyn Alpha>()).await;
            println!("served");
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    use std::os::unix::ffi::OsStrExt;
    let not_utf8 = std::ffi::OsStr::from_bytes(b"80\xff80");
    for (name, refusal) in [
        ("PORT", Some("bind-invalid: PORT")),
        ("CARAVAN_RPC_BIND_ADDR", Some("bind-invalid: CARAVAN_RPC_BIND_ADDR")),
        ("CARAVAN_RPC_ROLE", Some("role-invalid: CARAVAN_RPC_ROLE")),
        ("CARAVAN_RPC_AUTH", Some("auth-invalid: CARAVAN_RPC_AUTH")),
        ("CARAVAN_RPC_MAX_BODY_BYTES", Some("body-limit-invalid: CARAVAN_RPC_MAX_BODY_BYTES")),
        ("CARAVAN_RPC_PEERS", Some("peers-invalid: CARAVAN_RPC_PEERS")),
        ("CARAVAN_RPC_PEER_BETA", Some("peers-invalid: CARAVAN_RPC_PEER_BETA")),
        ("SOME_APPLICATION_SETTING", None),
    ] {
        let out = support::output(
            support::command(TEST, &[("CARAVAN_RPC_SHARED_SECRET", "s")])
                .env(name, not_utf8)
                .stdin(std::process::Stdio::null()),
        );
        match refusal {
            Some(refusal) => {
                support::assert_exit(&out, 2);
                assert_eq!(
                    support::refusal_lines(&out),
                    [format!("caravan-rpc: refused: {refusal}")],
                    "{name}"
                );
            }
            None => {
                support::assert_exit(&out, 0);
                assert!(String::from_utf8_lossy(&out.stdout).contains("served"), "{name}");
            }
        }
    }
}

/// An explicit body limit must be positive: `0` is an error, never coerced.
#[test]
#[should_panic(expected = "max_body_bytes must be positive; got 0")]
fn serve_refuses_a_zero_body_limit() {
    let _ = Serve::new().max_body_bytes(0);
}

#[test]
#[should_panic(expected = "max_body_bytes must be positive; got 0")]
fn the_function_adapter_refuses_a_zero_body_limit() {
    let _ = FunctionAdapter::new().max_body_bytes(0);
}

/// Under `main+serve`, `main` panics while it builds its future (`construct`)
/// or while that future runs (`poll`), after a call was accepted: the held
/// call still completes, and the process exits `1`, never `101`.
fn main_panics_with_a_held_call(construct: bool) {
    provide::<dyn Holder>(Arc::new(HolderImpl));
    let release_soon = || {
        std::thread::spawn(|| {
            std::thread::sleep(Duration::from_millis(300));
            RELEASE.send_replace(true);
        });
    };
    let result = if construct {
        support::runtime().block_on(caravan_rpc::run(move || {
            // The held call is in flight before main is even built.
            while !*ENTERED.borrow() {
                std::thread::sleep(Duration::from_millis(5));
            }
            release_soon();
            panic!("main failed while building its future");
            #[allow(unreachable_code)]
            async {
                Ok::<(), RpcError>(())
            }
        }))
    } else {
        support::runtime().block_on(caravan_rpc::run(move || async move {
            let _ = ENTERED.subscribe().wait_for(|v| *v).await;
            release_soon();
            panic!("main failed while running");
            #[allow(unreachable_code)]
            Ok::<(), RpcError>(())
        }))
    };
    unreachable!("main+serve exits: {result:?}");
}

#[test]
fn main_panicking_while_built_drains_and_exits_1() {
    if support::child("main_panicking_while_built_drains_and_exits_1") {
        main_panics_with_a_held_call(true);
    }
    let (out, held) = run_with_a_held_call("main_panicking_while_built_drains_and_exits_1");
    support::assert_exit(&out, 1);
    assert_eq!(held, Ok((200, r#"{"ok":true,"result":"held"}"#.to_string())));
}

#[test]
fn main_panicking_while_polled_drains_and_exits_1() {
    if support::child("main_panicking_while_polled_drains_and_exits_1") {
        main_panics_with_a_held_call(false);
    }
    let (out, held) = run_with_a_held_call("main_panicking_while_polled_drains_and_exits_1");
    support::assert_exit(&out, 1);
    assert_eq!(held, Ok((200, r#"{"ok":true,"result":"held"}"#.to_string())));
}

/// An ordinary trait with the same name as the `#[wagon]` trait below.
mod plain {
    #[allow(dead_code)]
    pub trait Shadow: Send + Sync {
        fn value(&self) -> i64;
    }
}

#[wagon]
trait Shadow: Send + Sync {
    fn value(&self) -> Result<i64, RpcError>;
}

struct PlainShadow;

impl plain::Shadow for PlainShadow {
    fn value(&self) -> i64 {
        1
    }
}

/// A `#[wagon]` trait's provider is matched by its type only: a provider of
/// an unrelated trait with the same name is not one. Mounting refuses
/// `no-provider`, and standalone serving refuses before it binds.
#[test]
fn a_provider_of_another_trait_with_the_same_name_is_not_a_provider() {
    const TEST: &str = "a_provider_of_another_trait_with_the_same_name_is_not_a_provider";
    if support::child(TEST) {
        provide::<dyn plain::Shadow>(Arc::new(PlainShadow));
        let refusal = Mount::new()
            .interface::<dyn Shadow>()
            .build()
            .unwrap_err()
            .refusal()
            .cloned()
            .expect("a start-up refusal");
        assert_eq!(refusal.line(), "caravan-rpc: refused: no-provider: Shadow");
        println!("mount refused");
        support::runtime()
            .block_on(Serve::new().interface::<dyn Shadow>().host("127.0.0.1").run())
            .unwrap();
        unreachable!("a refusal exits");
    }
    let port = support::free_port();
    let out = support::spawn(
        TEST,
        &[("CARAVAN_RPC_SHARED_SECRET", "s"), ("PORT", &port.to_string())],
    );
    support::assert_exit(&out, 2);
    assert!(String::from_utf8_lossy(&out.stdout).contains("mount refused"));
    assert_eq!(support::refusal_lines(&out), ["caravan-rpc: refused: no-provider: Shadow"]);
    // Refused before binding: the port was never taken.
    assert!(std::net::TcpListener::bind(("127.0.0.1", port)).is_ok());
}

/// `token-invalid` (spec §7): the selected credential is not valid UTF-8 in
/// the environment. Each case runs a fresh child with real environment bytes.
/// The child of the credential tests. `TEST_MODE=serve` serves Alpha
/// standalone; `TEST_MODE=client` builds a Beta client (with the explicit
/// token `TEST_EXPLICIT_TOKEN`, when set) and prints the outcome.
fn credential_child() {
    if std::env::var("TEST_MODE").unwrap() == "serve" {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        support::runtime().block_on(async {
            let (handle, task) = serve_in_background(Serve::new().interface::<dyn Alpha>()).await;
            println!("served");
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    provide::<dyn Beta>(Arc::new(Named("local-beta")));
    let mut options = ClientOptions::new();
    if let Ok(token) = std::env::var("TEST_EXPLICIT_TOKEN") {
        options = options.token(token);
    }
    match client_with::<dyn Beta>(options) {
        Ok(_) => println!("client built"),
        Err(ClientError::Refused(r)) => println!("client refused: {}", r.line()),
        Err(e) => panic!("{e}"),
    }
    if std::env::var("TEST_EXPLICIT_TOKEN").is_err() {
        let panicked = std::panic::catch_unwind(|| client::<dyn Beta>()).map(|_| ());
        if let Err(p) = panicked {
            println!("client() panicked: {}", p.downcast_ref::<String>().unwrap());
        }
    }
}

#[cfg(unix)]
#[test]
fn a_selected_token_that_is_not_utf8_is_refused_as_token_invalid() {
    const TEST: &str = "a_selected_token_that_is_not_utf8_is_refused_as_token_invalid";
    if support::child(TEST) {
        credential_child();
        return;
    }
    use std::os::unix::ffi::OsStrExt;
    let bad = std::ffi::OsStr::from_bytes(b"sec\xffret");
    let peer = "http://127.0.0.1:9";
    let run = |mode: &str, valid: &[(&str, &str)], invalid: &str| {
        let mut settings = vec![("TEST_MODE", mode)];
        settings.extend_from_slice(valid);
        let out = support::output(
            support::command(TEST, &settings)
                .env(invalid, bad)
                .stdin(std::process::Stdio::null()),
        );
        // The refusal names the setting, never its value.
        assert!(!out.stderr.windows(4).any(|w| w == b"\xffret"), "{out:?}");
        assert!(!out.stdout.windows(4).any(|w| w == b"\xffret"), "{out:?}");
        out
    };
    let stdout = |out: &std::process::Output| String::from_utf8_lossy(&out.stdout).into_owned();

    // Server side: the shared secret is the served interface's token.
    let out = run("serve", &[], "CARAVAN_RPC_SHARED_SECRET");
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: token-invalid: CARAVAN_RPC_SHARED_SECRET"]
    );
    // The per-interface token wins: the shared secret is not selected.
    let out = run("serve", &[("CARAVAN_RPC_TOKEN_ALPHA", "t")], "CARAVAN_RPC_SHARED_SECRET");
    support::assert_exit(&out, 0);
    assert!(stdout(&out).contains("served"));
    // The per-interface token itself.
    let out = run("serve", &[("CARAVAN_RPC_SHARED_SECRET", "s")], "CARAVAN_RPC_TOKEN_ALPHA");
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_ALPHA"]
    );

    // Caller side: the token Beta's client would send.
    let line = "caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_BETA";
    let out = run("client", &[("CARAVAN_RPC_PEER_BETA", peer)], "CARAVAN_RPC_TOKEN_BETA");
    support::assert_exit(&out, 0);
    assert!(stdout(&out).contains(&format!("client refused: {line}")), "{}", stdout(&out));
    assert!(stdout(&out).contains(&format!("client() panicked: {line}")), "{}", stdout(&out));
    // A tokenSetting target is the selected credential when nothing earlier is set.
    let peers = format!(r#"{{"Beta":{{"mode":"http","url":"{peer}","tokenSetting":"APP_TOKEN"}}}}"#);
    let out = run("client", &[("CARAVAN_RPC_PEERS", &peers)], "APP_TOKEN");
    assert!(
        stdout(&out).contains("client refused: caravan-rpc: refused: token-invalid: APP_TOKEN"),
        "{}",
        stdout(&out)
    );
    // Not selected, so not refused: an explicit token, an earlier valid token,
    // or a callee in process.
    let explicit = [("CARAVAN_RPC_PEER_BETA", peer), ("TEST_EXPLICIT_TOKEN", "explicit")];
    let out = run("client", &explicit, "CARAVAN_RPC_TOKEN_BETA");
    assert!(stdout(&out).contains("client built"), "{}", stdout(&out));
    let earlier = [("CARAVAN_RPC_PEER_BETA", peer), ("CARAVAN_RPC_TOKEN_BETA", "t")];
    let out = run("client", &earlier, "CARAVAN_RPC_SHARED_SECRET");
    assert!(stdout(&out).contains("client built"), "{}", stdout(&out));
    let out = run("client", &[], "CARAVAN_RPC_SHARED_SECRET");
    assert!(stdout(&out).contains("client built"), "{}", stdout(&out));
}

/// Caravan's credential grammar (`wire/startup-v2.md` §7.4): the selected,
/// non-empty bearer credential is made of the bytes `0x21` through `0x7E`. A
/// server refuses before binding and a client when it is built, naming the
/// setting or the argument (`token`), never the value.
#[test]
fn a_selected_credential_outside_visible_ascii_is_refused() {
    const TEST: &str = "a_selected_credential_outside_visible_ascii_is_refused";
    if support::child(TEST) {
        credential_child();
        return;
    }
    let peer = "http://127.0.0.1:9";
    let stdout = |out: &std::process::Output| String::from_utf8_lossy(&out.stdout).into_owned();
    let hidden = |out: &std::process::Output, value: &str| {
        let all = format!("{}{}", stdout(out), String::from_utf8_lossy(&out.stderr));
        assert!(!all.contains(value), "the value leaked: {all}");
    };
    // Server side: Latin-1, beyond Latin-1, a space, a control character, DEL.
    for value in ["s\u{e9}cret", "s\u{20ac}cret", "a, Bearer b", "a\tb", "a\u{7f}b"] {
        let settings = [("TEST_MODE", "serve"), ("CARAVAN_RPC_SHARED_SECRET", value)];
        let out = support::spawn(TEST, &settings);
        support::assert_exit(&out, 2);
        assert_eq!(
            support::refusal_lines(&out),
            ["caravan-rpc: refused: token-invalid: CARAVAN_RPC_SHARED_SECRET"]
        );
        assert!(!stdout(&out).contains("served"));
        hidden(&out, value);
    }
    // The boundaries and punctuation outside RFC 6750's b64token are kept.
    let boundaries = [("TEST_MODE", "serve"), ("CARAVAN_RPC_TOKEN_ALPHA", "!#~")];
    let out = support::spawn(TEST, &boundaries);
    support::assert_exit(&out, 0);
    assert!(stdout(&out).contains("served"));
    // A shadowed malformed credential is not selected.
    let shadowed = [
        ("TEST_MODE", "serve"),
        ("CARAVAN_RPC_TOKEN_ALPHA", "t"),
        ("CARAVAN_RPC_SHARED_SECRET", "a b"),
    ];
    support::assert_exit(&support::spawn(TEST, &shadowed), 0);

    // Caller side: the setting Beta's client would send, and the argument.
    let client = |settings: &[(&str, &str)]| {
        let mut all = vec![("TEST_MODE", "client"), ("CARAVAN_RPC_PEER_BETA", peer)];
        all.extend_from_slice(settings);
        let out = support::spawn(TEST, &all);
        support::assert_exit(&out, 0);
        out
    };
    let out = client(&[("CARAVAN_RPC_TOKEN_BETA", "s\u{e9}cret")]);
    let line = "caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_BETA";
    assert!(stdout(&out).contains(&format!("client refused: {line}")), "{}", stdout(&out));
    assert!(stdout(&out).contains(&format!("client() panicked: {line}")), "{}", stdout(&out));
    hidden(&out, "s\u{e9}cret");
    let out = client(&[("TEST_EXPLICIT_TOKEN", "a\u{7f}b")]);
    assert!(
        stdout(&out).contains("client refused: caravan-rpc: refused: token-invalid: token"),
        "{}",
        stdout(&out)
    );
    hidden(&out, "a\u{7f}b");
    // Not selected, so not checked: a valid explicit token, an explicit empty
    // token (it sends no header), and a local callee.
    for token in ["t", ""] {
        let out = client(&[("CARAVAN_RPC_TOKEN_BETA", "a b"), ("TEST_EXPLICIT_TOKEN", token)]);
        assert!(stdout(&out).contains("client built"), "{}", stdout(&out));
    }
    let out = support::spawn(
        TEST,
        &[("TEST_MODE", "client"), ("CARAVAN_RPC_SHARED_SECRET", "a b")],
    );
    assert!(stdout(&out).contains("client built"), "{}", stdout(&out));
}

/// A malformed shared secret that a served interface's own token shadows is
/// not selected, so it is not checked, and the server does not read it as
/// its fallback for other interfaces either: the interface is served, and a
/// request for an interface it does not serve gets the identical `401`,
/// whatever credential it carries (a valid shadowed secret included).
#[test]
fn a_shadowed_shared_secret_is_never_read() {
    const TEST: &str = "a_shadowed_shared_secret_is_never_read";
    if support::child(TEST) {
        provide::<dyn Alpha>(Arc::new(Named("local-alpha")));
        support::runtime().block_on(async {
            let (handle, task) = serve_in_background(Serve::new().interface::<dyn Alpha>()).await;
            let url = format!("http://127.0.0.1:{}/_caravan/rpc", handle.port());
            let http = reqwest::Client::new();
            let probes = [
                ("Alpha", Some("t")),
                ("Unknown", Some("t")),
                ("Unknown", Some("s")),
                ("Unknown", None),
            ];
            for (interface, token) in probes {
                let mut req = http
                    .post(format!("{url}/{interface}/origin"))
                    .header("X-Caravan-Rpc-Version", "2")
                    .header("X-Caravan-Rpc-Interface", interface)
                    .header("Content-Type", "application/json")
                    .body(r#"{"args":{}}"#);
                if let Some(token) = token {
                    req = req.header("Authorization", format!("Bearer {token}"));
                }
                let resp = req.send().await.unwrap();
                let status = resp.status().as_u16();
                let body = resp.text().await.unwrap();
                println!("
probe: {interface} {} {status} {body}", token.unwrap_or("-"));
            }
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let check = |out: std::process::Output| {
        support::assert_exit(&out, 0);
        let stdout = String::from_utf8_lossy(&out.stdout).into_owned();
        let lines: Vec<&str> = stdout.lines().filter_map(|l| l.strip_prefix("probe: ")).collect();
        assert_eq!(lines.len(), 4, "{stdout}");
        assert_eq!(lines[0], r#"Alpha t 200 {"ok":true,"result":"local-alpha"}"#, "{stdout}");
        let unknown: Vec<&str> = lines[1..]
            .iter()
            .map(|l| l.splitn(3, ' ').nth(2).unwrap())
            .collect();
        assert!(unknown.iter().all(|u| *u == unknown[0]), "{stdout}");
        assert!(unknown[0].starts_with("401 "), "{stdout}");
    };
    // A valid shared secret that no served interface selects.
    check(support::spawn(
        TEST,
        &[("CARAVAN_RPC_TOKEN_ALPHA", "t"), ("CARAVAN_RPC_SHARED_SECRET", "s")],
    ));
    // One that is not valid UTF-8 in the environment.
    #[cfg(unix)]
    {
        use std::os::unix::ffi::OsStrExt;
        let out = support::output(
            support::command(TEST, &[("CARAVAN_RPC_TOKEN_ALPHA", "t")])
                .env("CARAVAN_RPC_SHARED_SECRET", std::ffi::OsStr::from_bytes(b"sec\xffret"))
                .stdin(std::process::Stdio::null()),
        );
        check(out);
    }
}
