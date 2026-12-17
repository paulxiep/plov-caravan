//! Verify the proc-macro lowers borrowed args (`&str`, `&[&str]`, `&[u8]`,
//! `&Value`) and encodes byte slices as strict padded base64 on Wire 2.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::sync::Arc;

use serde_json::{Value, json};
use thiserror::Error;

use caravan_rpc::codec::{HEADER_INTERFACE, HEADER_WIRE_VERSION, PATH_PREFIX, WIRE_VERSION};
use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, RpcRemoteError, client_with, provide, wagon};

#[derive(Debug, Clone, PartialEq, Error)]
pub enum BorrowedEmbError {
    #[error("input text was empty")]
    Empty,
    #[error("batch too large: {0}")]
    BatchTooLarge(usize),
    #[error(transparent)]
    Rpc(#[from] RpcError),
}

#[wagon]
pub trait BorrowedEmbedder: Send + Sync {
    fn embed_one(&self, text: &str) -> Result<Vec<f32>, BorrowedEmbError>;
    fn embed_batch(&self, texts: &[&str]) -> Result<Vec<Vec<f32>>, BorrowedEmbError>;
    fn echo_raw_bytes(&self, payload: &[u8]) -> Result<Vec<u8>, BorrowedEmbError>;
    fn echo_optional_str(&self, tag: Option<&str>) -> Result<Option<String>, BorrowedEmbError>;
    fn echo_optional_bytes(&self, payload: Option<&[u8]>) -> Result<Option<Vec<u8>>, BorrowedEmbError>;
    fn echo_byte_slices(&self, chunks: &[&[u8]]) -> Result<Vec<Vec<u8>>, BorrowedEmbError>;
    fn label<'a>(&self, text: &'a str, #[default = None] send: Option<&'a str>) -> Result<String, BorrowedEmbError>;
    fn greet(
        &self,
        #[default = "world"] name: &str,
        r#type: &str,
        #[default = b"ok"] tag: &[u8],
    ) -> Result<String, BorrowedEmbError>;
    fn inspect_json(&self, doc: &Value) -> Result<Value, BorrowedEmbError>;
    fn dimension(&self) -> Result<usize, BorrowedEmbError>;
}

struct ByteEmbedder;

impl BorrowedEmbedder for ByteEmbedder {
    fn embed_one(&self, text: &str) -> Result<Vec<f32>, BorrowedEmbError> {
        if text.is_empty() {
            return Err(BorrowedEmbError::Empty);
        }
        let mut v: Vec<f32> = text.bytes().map(|b| b as f32).collect();
        v.resize(4, 0.0);
        Ok(v)
    }

    fn embed_batch(&self, texts: &[&str]) -> Result<Vec<Vec<f32>>, BorrowedEmbError> {
        if texts.len() > 10 {
            return Err(BorrowedEmbError::BatchTooLarge(texts.len()));
        }
        texts.iter().map(|t| self.embed_one(t)).collect()
    }

    fn echo_raw_bytes(&self, payload: &[u8]) -> Result<Vec<u8>, BorrowedEmbError> {
        Ok(payload.to_vec())
    }

    fn echo_optional_str(&self, tag: Option<&str>) -> Result<Option<String>, BorrowedEmbError> {
        Ok(tag.map(str::to_owned))
    }

    fn echo_optional_bytes(
        &self,
        payload: Option<&[u8]>,
    ) -> Result<Option<Vec<u8>>, BorrowedEmbError> {
        Ok(payload.map(<[u8]>::to_vec))
    }

    fn echo_byte_slices(&self, chunks: &[&[u8]]) -> Result<Vec<Vec<u8>>, BorrowedEmbError> {
        Ok(chunks.iter().map(|c| c.to_vec()).collect())
    }

    fn label<'a>(&self, text: &'a str, send: Option<&'a str>) -> Result<String, BorrowedEmbError> {
        Ok(format!("{text}:{}", send.unwrap_or("default")))
    }

    fn greet(&self, name: &str, r#type: &str, tag: &[u8]) -> Result<String, BorrowedEmbError> {
        let tag_str = String::from_utf8_lossy(tag);
        Ok(format!("{}:{name}:{tag_str}", r#type))
    }

    fn inspect_json(&self, doc: &Value) -> Result<Value, BorrowedEmbError> {
        Ok(doc.clone())
    }

    fn dimension(&self) -> Result<usize, BorrowedEmbError> {
        Ok(4)
    }
}

async fn spawn_server(impl_arc: Arc<dyn BorrowedEmbedder>) -> u16 {
    provide::<dyn BorrowedEmbedder>(impl_arc);
    let mounted = Mount::new().interface::<dyn BorrowedEmbedder>().build().unwrap();
    support::serve_routes(mounted.routes()).await
}

#[test]
fn borrowed_args_and_bytes_roundtrip() {
    in_child!("borrowed_args_and_bytes_roundtrip", &[("CARAVAN_RPC_AUTH", "none")], borrowed_args_and_bytes_roundtrip_body())
}

async fn borrowed_args_and_bytes_roundtrip_body() {
    let server_impl: Arc<dyn BorrowedEmbedder> = Arc::new(ByteEmbedder);
    let port = spawn_server(server_impl).await;
    let base_url = format!("http://127.0.0.1:{port}");
    let client = client_with::<BorrowedEmbedderHttpClient>(ClientOptions::new().url(&base_url)).unwrap();

    assert_eq!(
        client.embed_one("hi"),
        Ok(vec![104.0, 105.0, 0.0, 0.0])
    );
    assert_eq!(
        client.embed_batch(&["a", "bb"]),
        Ok(vec![vec![97.0, 0.0, 0.0, 0.0], vec![98.0, 98.0, 0.0, 0.0]])
    );
    assert_eq!(client.dimension(), Ok(4));

    // Non-UTF-8 binary payload round-trips cleanly as base64.
    let raw = [0xff, 0x00, 0xfe, 0x80];
    assert_eq!(client.echo_raw_bytes(&raw), Ok(raw.to_vec()));

    let call = {
        let text = String::from("batch");
        let address = String::from("inbox");
        client.label_call(&text)._send(Some(&address))
    };
    assert_eq!(call.send(), Ok("batch:inbox".into()));
    assert_eq!(client.label_call("batch").send(), Ok("batch:default".into()));
    assert_eq!(client.label("batch", Some("queue")), Ok("batch:queue".into()));

    // Borrowed Option<&str>, Option<&[u8]>, and &[&[u8]] round-trip cleanly.
    assert_eq!(client.echo_optional_str(Some("v2")), Ok(Some("v2".into())));
    assert_eq!(client.echo_optional_str(None), Ok(None));
    assert_eq!(
        client.echo_optional_bytes(Some(&raw)),
        Ok(Some(raw.to_vec()))
    );
    assert_eq!(client.echo_optional_bytes(None), Ok(None));
    let slices: [&[u8]; 2] = [&[0xff, 0x00], &[0x01, 0x02, 0x03]];
    assert_eq!(
        client.echo_byte_slices(&slices),
        Ok(vec![vec![0xff, 0x00], vec![0x01, 0x02, 0x03]])
    );

    // Borrowed natural defaults (`#[default = "world"] name: &str`, `#[default = b"ok"] tag: &[u8]`)
    // and raw identifier parameter (`r#type` -> JSON key `"type"`).
    assert_eq!(
        client.greet_call("hello").send(),
        Ok("hello:world:ok".to_string())
    );
    assert_eq!(
        client.greet("alice", "hello", b"v2"),
        Ok("hello:alice:v2".to_string())
    );

    let raw_client = reqwest::Client::new();
    let resp = raw_client
        .post(format!("{base_url}{PATH_PREFIX}BorrowedEmbedder/greet"))
        .header(HEADER_WIRE_VERSION, WIRE_VERSION)
        .header(HEADER_INTERFACE, "BorrowedEmbedder")
        .header("Content-Type", "application/json")
        .body(json!({ "args": { "type": "raw" } }).to_string())
        .send()
        .await
        .unwrap();
    assert_eq!(resp.status(), 200);
    let body = support::answer(200, &resp.bytes().await.unwrap());
    assert_eq!(body, json!({ "ok": true, "result": "raw:world:ok" }));

    // Borrowed `&serde_json::Value` round-trips cleanly.
    let doc = json!({"k": [1, true, "ok"]});
    assert_eq!(client.inspect_json(&doc), Ok(doc));

    // Plain Display error encodes with short Rust type name as `code`.
    let err = client.embed_one("").unwrap_err();
    assert_eq!(
        err,
        BorrowedEmbError::Rpc(RpcError::Remote(RpcRemoteError::new(
            "BorrowedEmbError",
            "input text was empty"
        )))
    );
}
