//! Verify that synchronous and asynchronous Lambda Function URL (SigV4) calls
//! enforce their deadline across credential lookup, signing, and HTTP I/O, and
//! never send a POST after deadline expiry.

#![cfg(all(feature = "client", feature = "server"))]

use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use async_trait::async_trait;
use axum::Router;
use axum::routing::{get, post};
use serde_json::json;

use caravan_rpc::{PeerEntry, RpcError, RpcTransportError, wagon};

#[wagon]
pub trait SyncLambdaPing: Send + Sync {
    fn ping(&self, msg: &str) -> Result<String, RpcError>;
}

#[wagon]
#[async_trait]
pub trait AsyncLambdaPing: Send + Sync {
    async fn ping(&self, msg: &str) -> Result<String, RpcError>;
}

async fn spawn_slow_creds_server(delay: Duration) -> u16 {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind slow creds server");
    let port = listener.local_addr().expect("addr").port();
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
    tokio::time::sleep(Duration::from_millis(20)).await;
    port
}

async fn spawn_counting_rpc_server(counter: Arc<AtomicUsize>) -> u16 {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind rpc server");
    let port = listener.local_addr().expect("addr").port();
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
    tokio::time::sleep(Duration::from_millis(20)).await;
    port
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn sync_and_async_lambda_calls_respect_deadline_during_credential_lookup() {
    let cred_port = spawn_slow_creds_server(Duration::from_millis(500)).await;
    let post_count = Arc::new(AtomicUsize::new(0));
    let rpc_port = spawn_counting_rpc_server(post_count.clone()).await;

    // Configure AWS SDK to use the local delayed container credentials provider.
    unsafe {
        std::env::remove_var("AWS_ACCESS_KEY_ID");
        std::env::remove_var("AWS_SECRET_ACCESS_KEY");
        std::env::remove_var("AWS_SESSION_TOKEN");
        std::env::remove_var("AWS_PROFILE");
        std::env::remove_var("AWS_WEB_IDENTITY_TOKEN_FILE");
        std::env::set_var("AWS_EC2_METADATA_DISABLED", "true");
        std::env::set_var("AWS_REGION", "us-east-1");
        std::env::set_var(
            "AWS_CONTAINER_CREDENTIALS_FULL_URI",
            format!("http://127.0.0.1:{cred_port}/creds"),
        );
    }

    let function_url = format!("http://127.0.0.1:{rpc_port}");

    // 1. Synchronous Lambda client with 80ms timeout against 500ms credential provider.
    let sync_client = SyncLambdaPingHttpClient::from_peer(PeerEntry::Lambda {
        function_url: function_url.clone(),
    })
    .with_timeout(Duration::from_millis(80));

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
    let async_client = AsyncLambdaPingHttpClient::from_peer(PeerEntry::Lambda { function_url })
        .with_timeout(Duration::from_millis(80));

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
    let client = async_client.with_timeout(Duration::from_secs(5));
    assert_eq!(client.ping("hello").await.unwrap(), "pong");
    assert_eq!(post_count.load(Ordering::SeqCst), 1);
}
