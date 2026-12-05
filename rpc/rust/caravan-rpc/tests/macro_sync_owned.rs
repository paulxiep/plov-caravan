//! Verify owned sync `#[wagon]` traits on Wire 2, including safe integer bounds,
//! closed structs with `#[serde(skip)]` and `#[serde(rename = ...)]`, optional
//! `#[default = ...]` parameters, and acronym-aware router builder naming.

#![cfg(all(feature = "client", feature = "server"))]

use std::collections::BTreeMap;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use thiserror::Error;

use caravan_rpc::codec::{
    HEADER_INTERFACE, HEADER_WIRE_VERSION, MAX_SAFE_INT, MIN_SAFE_INT, PATH_PREFIX, WIRE_VERSION,
};
use caravan_rpc::{Bytes, RpcContractError, RpcError, RpcRemoteError, wagon};

#[derive(Debug, Clone, PartialEq, Error)]
pub enum DemoError {
    #[error("input was empty")]
    Empty,
    #[error("input too long: {0}")]
    TooLong(usize),
    #[error(transparent)]
    Rpc(#[from] RpcError),
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Record {
    pub count: i64,
    #[serde(rename = "short_label")]
    pub label: String,
    pub payload: Bytes,
    #[serde(skip)]
    pub server_only: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub enum ModeWithOther {
    Known,
    #[serde(other)]
    Other,
}

#[wagon]
pub trait DemoEmbedder: Send + Sync {
    fn embed(&self, text: String) -> Result<Vec<f32>, DemoError>;
    fn echo_record(
        &self,
        rec: Record,
        #[default = 7] factor: i64,
    ) -> Result<(Record, i64), DemoError>;
    fn echo_nested_bytes(
        &self,
        chunks: Vec<Vec<u8>>,
        named: BTreeMap<String, Vec<u8>>,
    ) -> Result<(Vec<Vec<u8>>, BTreeMap<String, Vec<u8>>), DemoError>;
    fn check_mode(&self, mode: ModeWithOther) -> Result<ModeWithOther, DemoError>;
    fn dimension(&self) -> Result<usize, DemoError>;
}

struct DemoImpl {
    mode_invoked: Arc<AtomicBool>,
}

impl DemoEmbedder for DemoImpl {
    fn embed(&self, text: String) -> Result<Vec<f32>, DemoError> {
        if text.is_empty() {
            return Err(DemoError::Empty);
        }
        if text.len() > 100 {
            return Err(DemoError::TooLong(text.len()));
        }
        let mut v: Vec<f32> = text.bytes().map(|b| b as f32).collect();
        v.resize(4, 0.0);
        Ok(v)
    }

    fn echo_record(&self, mut rec: Record, factor: i64) -> Result<(Record, i64), DemoError> {
        rec.server_only = "must-not-leak".to_string();
        Ok((rec, factor))
    }

    fn echo_nested_bytes(
        &self,
        chunks: Vec<Vec<u8>>,
        named: BTreeMap<String, Vec<u8>>,
    ) -> Result<(Vec<Vec<u8>>, BTreeMap<String, Vec<u8>>), DemoError> {
        Ok((chunks, named))
    }

    fn check_mode(&self, mode: ModeWithOther) -> Result<ModeWithOther, DemoError> {
        self.mode_invoked.store(true, Ordering::SeqCst);
        Ok(mode)
    }

    fn dimension(&self) -> Result<usize, DemoError> {
        Ok(4)
    }
}

/// Acronym-aware naming check: `LLMExtraction` -> `build_llm_extraction_router`.
#[wagon]
pub trait LLMExtraction: Send + Sync {
    fn extract(&self, text: String) -> Result<String, RpcError>;
}

struct StubLLM;
impl LLMExtraction for StubLLM {
    fn extract(&self, text: String) -> Result<String, RpcError> {
        Ok(text)
    }
}

async fn spawn_server(impl_arc: Arc<dyn DemoEmbedder>) -> u16 {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind");
    let port = listener.local_addr().expect("addr").port();
    let router = build_demo_embedder_router(impl_arc);
    tokio::spawn(async move {
        axum::serve(listener, router).await.expect("serve");
    });
    tokio::time::sleep(Duration::from_millis(30)).await;
    port
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn owned_roundtrip_defaults_bounds_and_closed_structs() {
    let mode_invoked = Arc::new(AtomicBool::new(false));
    let server_impl: Arc<dyn DemoEmbedder> = Arc::new(DemoImpl {
        mode_invoked: mode_invoked.clone(),
    });
    let port = spawn_server(server_impl).await;
    let base_url = format!("http://127.0.0.1:{port}");
    let client = DemoEmbedderHttpClient::new(&base_url);

    assert_eq!(client.embed("hi".into()), Ok(vec![104.0, 105.0, 0.0, 0.0]));
    assert_eq!(client.dimension(), Ok(4));

    // Plain Display error maps to Remote with short type name as code.
    assert_eq!(
        client.embed(String::new()),
        Err(DemoError::Rpc(RpcError::Remote(RpcRemoteError::new(
            "DemoError",
            "input was empty"
        ))))
    );

    // Closed struct round-trip: `#[serde(skip)]` stays off the wire,
    // `#[serde(rename = "short_label")]` round-trips, and omitted `factor` takes default 7.
    let rec = Record {
        count: MAX_SAFE_INT,
        label: "keep".into(),
        payload: Bytes::from(&[0xff, 0x00][..]),
        server_only: "client-only".into(),
    };
    let (echoed, factor) = client.echo_record_call(rec.clone()).send().unwrap();
    assert_eq!(echoed.count, MAX_SAFE_INT);
    assert_eq!(echoed.label, "keep");
    assert_eq!(echoed.payload, Bytes::from(&[0xff, 0x00][..]));
    assert_eq!(echoed.server_only, "");
    assert_eq!(factor, 7);

    // Out-of-range integer on client outbound fails with Contract bad-argument.
    let bad_rec = Record {
        count: MIN_SAFE_INT - 1,
        label: "bad".into(),
        payload: Bytes::default(),
        server_only: String::new(),
    };
    assert!(matches!(
        client.echo_record(bad_rec, 1),
        Err(DemoError::Rpc(RpcError::Contract(RpcContractError {
            status: 0,
            ref code,
            ..
        }))) if code == "bad-argument"
    ));

    // Nested Vec<Vec<u8>> and BTreeMap<String, Vec<u8>> round-trip and encode
    // as base64 strings on the wire (not JSON integer arrays).
    let chunks = vec![vec![0xff, 0x00], vec![0x01, 0x02, 0x03]];
    let mut named = BTreeMap::new();
    named.insert("a".to_string(), vec![0xff, 0x00]);
    named.insert("b".to_string(), vec![]);
    let (got_chunks, got_named) = client
        .echo_nested_bytes(chunks.clone(), named.clone())
        .unwrap();
    assert_eq!(got_chunks, chunks);
    assert_eq!(got_named, named);

    // Inspect raw wire JSON directly to verify base64 encoding (not integer arrays).
    let raw_client = reqwest::Client::new();
    let resp = raw_client
        .post(format!("{base_url}{PATH_PREFIX}DemoEmbedder/echo_nested_bytes"))
        .header(HEADER_WIRE_VERSION, WIRE_VERSION)
        .header(HEADER_INTERFACE, "DemoEmbedder")
        .header("Content-Type", "application/json")
        .body(
            json!({
                "args": {
                    "chunks": ["/wA=", "AQID"],
                    "named": { "a": "/wA=", "b": "" }
                }
            })
            .to_string(),
        )
        .send()
        .await
        .unwrap();
    assert_eq!(resp.status(), 200);
    let body: Value = resp.json().await.unwrap();
    assert_eq!(
        body,
        json!({
            "ok": true,
            "result": [["/wA=", "AQID"], { "a": "/wA=", "b": "" }]
        })
    );

    // Enum with `#[serde(other)]`: undeclared `"Unknown"` returns 400 bad-argument
    // before the service method runs; declared `"Known"` succeeds.
    let bad_mode_resp = raw_client
        .post(format!("{base_url}{PATH_PREFIX}DemoEmbedder/check_mode"))
        .header(HEADER_WIRE_VERSION, WIRE_VERSION)
        .header(HEADER_INTERFACE, "DemoEmbedder")
        .header("Content-Type", "application/json")
        .body(json!({ "args": { "mode": "Unknown" } }).to_string())
        .send()
        .await
        .unwrap();
    assert_eq!(bad_mode_resp.status(), 400);
    let bad_mode_body: Value = bad_mode_resp.json().await.unwrap();
    assert_eq!(bad_mode_body["error"]["code"], "bad-argument");
    assert!(
        !mode_invoked.load(Ordering::SeqCst),
        "service method must not run for undeclared enum variant"
    );

    assert_eq!(
        client.check_mode(ModeWithOther::Known),
        Ok(ModeWithOther::Known)
    );
    assert!(mode_invoked.load(Ordering::SeqCst));

    // Acronym-aware router builder name compiles and serves.
    let llm_router = build_llm_extraction_router(Arc::new(StubLLM));
    let llm_listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let llm_port = llm_listener.local_addr().unwrap().port();
    tokio::spawn(async move {
        axum::serve(llm_listener, llm_router).await.unwrap();
    });
    tokio::time::sleep(Duration::from_millis(20)).await;
    let llm_client = LLMExtractionHttpClient::new(format!("http://127.0.0.1:{llm_port}"));
    assert_eq!(llm_client.extract("ok".into()).unwrap(), "ok");
}
