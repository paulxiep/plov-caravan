//! End-to-end tests for `caravan_rpc::resources` — `BlobStore` and
//! `MessageQueue` inproc dispatch, `auto_register_resources`, and Wire 2 HTTP
//! round-trips.

#[cfg(all(feature = "client", feature = "server"))]
#[macro_use]
mod support;

use std::sync::{Arc, Mutex};

use caravan_rpc::resources::{BlobError, BlobStore, LocalFsBlobStore, auto_register_resources};
use caravan_rpc::{client, provide};

static ENV_TEST_LOCK: Mutex<()> = Mutex::new(());

fn env_test_guard() -> std::sync::MutexGuard<'static, ()> {
    ENV_TEST_LOCK
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
}

#[test]
fn localfs_roundtrip_via_client_dispatch() {
    let _guard = env_test_guard();

    let tmp = tempfile::tempdir().unwrap();
    let store = LocalFsBlobStore::new(tmp.path().to_str().unwrap()).unwrap();
    provide::<dyn BlobStore>(Arc::new(store));

    let blob = client::<dyn BlobStore>();
    blob.put("hello.txt", b"caravan").unwrap();
    assert!(blob.exists("hello.txt").unwrap());
    assert_eq!(blob.get("hello.txt").unwrap(), b"caravan");
    blob.delete("hello.txt").unwrap();
    assert!(!blob.exists("hello.txt").unwrap());
}

#[test]
fn localfs_rejects_path_traversal() {
    let _guard = env_test_guard();

    let tmp = tempfile::tempdir().unwrap();
    let store = LocalFsBlobStore::new(tmp.path().to_str().unwrap()).unwrap();
    match store.put("../escape.txt", b"x") {
        Err(BlobError::PathTraversal(_)) => {}
        other => panic!("expected PathTraversal; got {other:?}"),
    }
}

#[test]
fn auto_register_yaml_fallback_local_fs() {
    let _guard = env_test_guard();
    unsafe {
        std::env::remove_var("CARAVAN_BLOB_BACKEND");
        std::env::remove_var("S3_ENDPOINT_URL");
        std::env::remove_var("S3_BUCKET");
        std::env::remove_var("QUEUE_URL");
    }

    let tmp = tempfile::tempdir().unwrap();
    let yaml = format!(
        r#"
blob_storage:
  type: local_fs
  base_path: {}
"#,
        tmp.path().to_str().unwrap().replace('\\', "/")
    );
    let fallback: serde_yaml::Value = serde_yaml::from_str(&yaml).unwrap();

    auto_register_resources(Some(&fallback)).unwrap();

    let blob = client::<dyn BlobStore>();
    blob.put("from-fallback.bin", b"42").unwrap();
    assert_eq!(blob.get("from-fallback.bin").unwrap(), b"42");
}

#[test]
fn auto_register_unsupported_queue_scheme_errors() {
    let _guard = env_test_guard();
    unsafe {
        std::env::set_var("QUEUE_URL", "ftp://nope");
    }
    let res = auto_register_resources(None);
    unsafe {
        std::env::remove_var("QUEUE_URL");
    }
    let err = res.expect_err("expected error");
    let msg = err.to_string();
    assert!(
        msg.contains("ftp") || msg.contains("unsupported"),
        "unexpected error message: {msg}"
    );
}

#[cfg(all(feature = "client", feature = "server"))]
mod wire_resources {
    use std::sync::{Arc, Mutex};

    use serde_json::{Value, json};

    use caravan_rpc::mount::Mount;
    use caravan_rpc::resources::blob_store::{
        BlobError, BlobStore, BlobStoreHttpClient, LocalFsBlobStore,
    };
    use caravan_rpc::resources::queue::{MessageQueue, MessageQueueHttpClient, QueueError};
    use caravan_rpc::{ClientOptions, RpcError, client_with, provide};

    use super::support;

    struct InMemoryQueue {
        items: Mutex<Vec<(String, Value)>>,
    }

    impl InMemoryQueue {
        fn new() -> Self {
            Self {
                items: Mutex::new(Vec::new()),
            }
        }
    }

    impl MessageQueue for InMemoryQueue {
        fn publish(&self, _topic: &str, message: &Value) -> Result<String, QueueError> {
            let mut g = self.items.lock().unwrap();
            let id = format!("msg-{}", g.len() + 1);
            g.push((id.clone(), message.clone()));
            Ok(id)
        }

        fn consume(
            &self,
            _topic: &str,
            count: usize,
            _block_ms: usize,
        ) -> Result<Vec<(String, Value)>, QueueError> {
            let g = self.items.lock().unwrap();
            Ok(g.iter().take(count).cloned().collect())
        }

        fn ack(&self, _topic: &str, message_id: &str) -> Result<(), QueueError> {
            let mut g = self.items.lock().unwrap();
            g.retain(|(id, _)| id != message_id);
            Ok(())
        }

        fn extend_visibility(
            &self,
            _topic: &str,
            _message_id: &str,
            _seconds: u64,
        ) -> Result<(), QueueError> {
            Ok(())
        }
    }

    #[test]
    fn blob_store_http_wire_v2_roundtrip() {
        in_child!("wire_resources::blob_store_http_wire_v2_roundtrip", &[("CARAVAN_RPC_AUTH", "none")], blob_store_http_wire_v2_roundtrip_body())
    }

    async fn blob_store_http_wire_v2_roundtrip_body() {
        let tmp = tempfile::tempdir().unwrap();
        let store: Arc<dyn BlobStore> =
            Arc::new(LocalFsBlobStore::new(tmp.path().to_str().unwrap()).unwrap());
        provide::<dyn BlobStore>(store);
        let mounted = Mount::new().interface::<dyn BlobStore>().build().unwrap();
        let port = support::serve_routes(mounted.routes()).await;

        let client = client_with::<BlobStoreHttpClient>(
            ClientOptions::new().url(format!("http://127.0.0.1:{port}")),
        )
        .unwrap();
        let binary = [0xff_u8, 0x00, 0xfe, 0x80];
        client.put("bin/data.bin", &binary).unwrap();
        assert!(client.exists("bin/data.bin").unwrap());
        assert_eq!(client.get("bin/data.bin").unwrap(), binary);

        // Logical error crosses wire as BlobError::Rpc(RpcError::Remote(...)).
        let err = client.put("../escape", &binary).unwrap_err();
        assert!(matches!(err, BlobError::Rpc(RpcError::Remote(_))));

        client.delete("bin/data.bin").unwrap();
        assert!(!client.exists("bin/data.bin").unwrap());
    }

    #[test]
    fn message_queue_http_wire_v2_roundtrip() {
        in_child!("wire_resources::message_queue_http_wire_v2_roundtrip", &[("CARAVAN_RPC_AUTH", "none")], message_queue_http_wire_v2_roundtrip_body())
    }

    async fn message_queue_http_wire_v2_roundtrip_body() {
        let queue: Arc<dyn MessageQueue> = Arc::new(InMemoryQueue::new());
        provide::<dyn MessageQueue>(queue);
        let mounted = Mount::new().interface::<dyn MessageQueue>().build().unwrap();
        let port = support::serve_routes(mounted.routes()).await;

        let client = client_with::<MessageQueueHttpClient>(
            ClientOptions::new().url(format!("http://127.0.0.1:{port}")),
        )
        .unwrap();
        let msg = json!({"order_id": 42, "ok": true});
        let id = client.publish("orders", &msg).unwrap();
        assert_eq!(id, "msg-1");
        let batch = client.consume("orders", 10, 0).unwrap();
        assert_eq!(batch, vec![("msg-1".to_string(), msg)]);
        client.extend_visibility("orders", &id, 30).unwrap();
        client.ack("orders", &id).unwrap();
        assert!(client.consume("orders", 10, 0).unwrap().is_empty());
    }
}
