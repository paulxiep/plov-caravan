//! Verify that synchronous and asynchronous Lambda Function URL (SigV4) calls
//! enforce their deadline across credential lookup, signing, and HTTP I/O, and
//! never send a POST after deadline expiry.

//!
//! The function callee comes from the peer table, and the clients from
//! `client_with` after the caller checks, in a fresh process whose settings
//! and AWS variables are explicit.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use async_trait::async_trait;
use axum::Router;
use axum::routing::{get, post};
use serde_json::json;

use caravan_rpc::{ClientOptions, RpcError, RpcTransportError, client_with, wagon};

#[wagon]
pub trait SyncLambdaPing: Send + Sync {
    fn ping(&self, msg: &str) -> Result<String, RpcError>;
}

#[wagon]
#[async_trait]
pub trait AsyncLambdaPing: Send + Sync {
    async fn ping(&self, msg: &str) -> Result<String, RpcError>;
}

async fn spawn_slow_creds_server(port: u16, delay: Duration) {
    let listener = tokio::net::TcpListener::bind(("127.0.0.1", port))
        .await
        .expect("bind slow creds server");
    let app = Router::new().route(
        "/creds",
        get(move || async move {
            tokio::time::sleep(delay).await;
            axum::Json(json!({
                "AccessKeyId": "AKIAIOSFODNN7EXAMPLE",
                "SecretAccessKey": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
                "Token": "test-session-token",
                "Expiration": "2099-01-01T00:00:00Z"
            }))
        }),
    );
    tokio::spawn(async move {
        axum::serve(listener, app).await.expect("serve creds");
    });
}

async fn spawn_counting_rpc_server(port: u16, counter: Arc<AtomicUsize>) {
    let listener = tokio::net::TcpListener::bind(("127.0.0.1", port))
        .await
        .expect("bind rpc server");
    let app = Router::new().fallback(post(move |headers: axum::http::HeaderMap| {
        let counter = counter.clone();
        async move {
            counter.fetch_add(1, Ordering::SeqCst);
            assert!(headers["authorization"].to_str().unwrap().starts_with("AWS4-HMAC-SHA256 "));
            (
                [("x-caravan-rpc-version", "2")],
                axum::Json(json!({"ok": true, "result": "pong"})),
            )
        }
    }));
    tokio::spawn(async move {
        axum::serve(listener, app).await.expect("serve rpc");
    });
}

fn env_port(name: &str) -> u16 {
    std::env::var(name).unwrap().parse().unwrap()
}

#[test]
fn sync_and_async_lambda_calls_respect_deadline_during_credential_lookup() {
    const TEST: &str = "sync_and_async_lambda_calls_respect_deadline_during_credential_lookup";
    if support::child(TEST) {
        support::runtime().block_on(deadlines());
        return;
    }
    let cred_port = support::free_port();
    let rpc_port = support::free_port();
    let function_url = format!("http://127.0.0.1:{rpc_port}");
    let peers = format!(
        r#"{{"SyncLambdaPing":{{"mode":"function","url":"{function_url}"}},"AsyncLambdaPing":{{"mode":"function","url":"{function_url}"}}}}"#
    );
    let creds = format!("http://127.0.0.1:{cred_port}/creds");
    let out = support::spawn(
        TEST,
        &[
            ("CARAVAN_RPC_PEERS", &peers),
            ("AWS_EC2_METADATA_DISABLED", "true"),
            ("AWS_REGION", "us-east-1"),
            ("AWS_CONTAINER_CREDENTIALS_FULL_URI", &creds),
            ("TEST_CRED_PORT", &cred_port.to_string()),
            ("TEST_RPC_PORT", &rpc_port.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

async fn deadlines() {
    spawn_slow_creds_server(env_port("TEST_CRED_PORT"), Duration::from_millis(500)).await;
    let post_count = Arc::new(AtomicUsize::new(0));
    spawn_counting_rpc_server(env_port("TEST_RPC_PORT"), post_count.clone()).await;
    let timeout = |ms: u64| ClientOptions::new().timeout(Duration::from_millis(ms));

    // 1. Synchronous Lambda client with 80ms timeout against 500ms credential provider.
    let sync_client = client_with::<dyn SyncLambdaPing>(timeout(80)).unwrap();

    let t0 = Instant::now();
    let sync_err = sync_client.ping("hello").unwrap_err();
    let sync_elapsed = t0.elapsed();

    assert!(
        matches!(
            sync_err,
            RpcError::Transport(RpcTransportError {
                status: 0,
                is_timeout: true,
                ..
            })
        ),
        "expected Transport timeout with status 0, got {sync_err:?}"
    );
    assert!(
        sync_elapsed < Duration::from_millis(350),
        "sync Lambda call outlived 80ms deadline: took {sync_elapsed:?}"
    );

    // 2. Asynchronous Lambda client with 80ms timeout against 500ms credential provider.
    let async_client = client_with::<dyn AsyncLambdaPing>(timeout(80)).unwrap();

    let t1 = Instant::now();
    let async_err = async_client.ping("hello").await.unwrap_err();
    let async_elapsed = t1.elapsed();

    assert!(
        matches!(
            async_err,
            RpcError::Transport(RpcTransportError {
                status: 0,
                is_timeout: true,
                ..
            })
        ),
        "expected async Transport timeout with status 0, got {async_err:?}"
    );
    assert!(
        async_elapsed < Duration::from_millis(350),
        "async Lambda call outlived 80ms deadline: took {async_elapsed:?}"
    );

    // Wait past the 500ms credential provider delay and verify zero POSTs were sent.
    tokio::time::sleep(Duration::from_millis(600)).await;
    assert_eq!(
        post_count.load(Ordering::SeqCst),
        0,
        "no POST may be sent after deadline expiry"
    );

    // A canceled credential lookup must leave subsequent signed requests usable.
    let client = client_with::<dyn AsyncLambdaPing>(timeout(5_000)).unwrap();
    assert_eq!(client.ping("hello").await.unwrap(), "pong");
    assert_eq!(post_count.load(Ordering::SeqCst), 1);
}
