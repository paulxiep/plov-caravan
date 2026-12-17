//! A bytes parameter's default, through a real described wagon: a `Vec<u8>`
//! and a `caravan_rpc::Bytes` parameter behave the same for every default
//! form (`Vec::new()`, `vec![…]`, `Some(…)` and `#[default(json = "…")]`).
//! The build compares each with the file (this file compiles only if they
//! agree), the exporter writes each back as the file states it, and a call
//! that leaves the arguments out gets the file's values.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;
mod support;

use std::path::Path;
use std::sync::{Arc, OnceLock};

use caravan_rpc::codec::encode_base64;
// The export is read back by the reader (and kept for the kit when asked).
mod exported;
use exported::export_to;
use caravan_rpc::{Bytes, ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::{Value, json};

#[wagon(description = "trybuild/descriptions/bytes-defaults.interface.json")]
pub trait ByteDefaults: Send + Sync {
    fn vecs(
        &self,
        tag: String,
        #[default = Vec::new()] empty: Vec<u8>,
        #[default = vec![72, 105]] list: Vec<u8>,
        #[default(json = "\"SGk=\"")] json: Vec<u8>,
        #[default = Some(vec![72, 105])] maybe: Option<Vec<u8>>,
        #[default(json = "\"SGk=\"")] maybe_json: Option<Vec<u8>>,
    ) -> Result<Vec<String>, RpcError>;

    fn bytes(
        &self,
        tag: String,
        #[default = Vec::new()] empty: Bytes,
        #[default = vec![72, 105]] list: Bytes,
        #[default(json = "\"SGk=\"")] json: Bytes,
        #[default = Some(vec![72, 105])] maybe: Option<Bytes>,
        #[default(json = "\"SGk=\"")] maybe_json: Option<Bytes>,
    ) -> Result<Vec<String>, RpcError>;
}

/// Each value as the wire spells it: padded base64, or `null`.
fn spelled(values: &[Option<&[u8]>]) -> Vec<String> {
    values
        .iter()
        .map(|v| v.map_or_else(|| "null".to_string(), encode_base64))
        .collect()
}

struct Provider;

impl ByteDefaults for Provider {
    fn vecs(
        &self,
        _tag: String,
        empty: Vec<u8>,
        list: Vec<u8>,
        json: Vec<u8>,
        maybe: Option<Vec<u8>>,
        maybe_json: Option<Vec<u8>>,
    ) -> Result<Vec<String>, RpcError> {
        Ok(spelled(&[
            Some(&empty[..]),
            Some(&list[..]),
            Some(&json[..]),
            maybe.as_deref(),
            maybe_json.as_deref(),
        ]))
    }

    fn bytes(
        &self,
        _tag: String,
        empty: Bytes,
        list: Bytes,
        json: Bytes,
        maybe: Option<Bytes>,
        maybe_json: Option<Bytes>,
    ) -> Result<Vec<String>, RpcError> {
        Ok(spelled(&[
            Some(&empty[..]),
            Some(&list[..]),
            Some(&json[..]),
            maybe.as_deref(),
            maybe_json.as_deref(),
        ]))
    }
}

/// The file's defaults, in the parameters' order.
const DEFAULTS: [&str; 5] = ["", "SGk=", "SGk=", "SGk=", "SGk="];

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn ByteDefaults>(Arc::new(Provider));
        loopback::serve::<dyn ByteDefaults>()
    })
}

/// A raw call that sends only `tag`: the status and the body.
fn only_the_tag(method: &str) -> (u16, Value) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/ByteDefaults/{method}", base()))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "ByteDefaults@1.0.0")
        .body(json!({ "args": { "tag": "t" } }).to_string())
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    (status, support::answer(status, &response.bytes().expect("a body")))
}

#[test]
fn arguments_left_out_take_the_files_defaults() {
    for method in ["vecs", "bytes"] {
        let (status, body) = only_the_tag(method);
        assert_eq!(status, 200, "{method}: {body}");
        assert_eq!(body, json!({ "ok": true, "result": DEFAULTS }), "{method}");
    }
    let client = client_with::<ByteDefaultsHttpClient>(ClientOptions::new().url(base()))
        .expect("the client");
    assert_eq!(
        client.vecs_call("t".to_string()).send(),
        Ok(DEFAULTS.map(String::from).to_vec())
    );
    assert_eq!(
        client.bytes_call("t".to_string()).send(),
        Ok(DEFAULTS.map(String::from).to_vec())
    );
}

#[test]
fn the_export_writes_the_files_defaults() {
    let committed = std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("tests/trybuild/descriptions/bytes-defaults.interface.json"),
    )
    .expect("the committed file");
    let dir = tempfile::tempdir().expect("a temporary directory");
    let path = dir.path().join("out.interface.json");
    export_to::<dyn ByteDefaults>(&path, Some("1.0.0")).expect("the export");
    let written = std::fs::read(&path).expect("the exported file");
    assert!(
        written == committed,
        "the exported bytes differ from the committed bytes\n--- exported\n{}\n--- committed\n{}",
        String::from_utf8_lossy(&written),
        String::from_utf8_lossy(&committed)
    );
}
