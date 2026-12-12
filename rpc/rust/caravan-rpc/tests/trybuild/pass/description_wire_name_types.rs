// The other positions of a name Rust cannot spell: the interface
// (`#[wagon(name = "Self")]`), a named type and a declared error's variant
// (`#[wire(name = "Self")]`), and struct fields and enum values, whose wire
// names are Serde's (`#[serde(rename = "...")]`).
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{
    ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon, wagon_metadata,
};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub enum Mode {
    #[serde(rename = "Self")]
    Upper,
    #[serde(rename = "self")]
    Lower,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
#[wire(name = "Self")]
pub struct SelfRecord {
    #[serde(rename = "self")]
    pub self_: String,
    #[serde(rename = "crate")]
    pub crate_: String,
    #[serde(rename = "super")]
    pub super_: String,
    pub mode: Mode,
}

#[wagon(description = "../descriptions/reserved-types.interface.json", name = "Self")]
pub trait SelfApi: Send + Sync {
    #[wire(name = "self")]
    fn self_(&self, #[wire(name = "self")] record: SelfRecord) -> Result<SelfRecord, RpcError>;
}

#[derive(Debug, WagonError)]
pub enum FailError {
    #[wire(name = "Self")]
    SelfError { message: String },
    Other(RpcError),
}

#[wagon(description = "../descriptions/reserved-errors.interface.json")]
pub trait Failing: Send + Sync {
    fn fail(&self) -> Result<(), FailError>;
}

struct Echo;

impl SelfApi for Echo {
    fn self_(&self, mut record: SelfRecord) -> Result<SelfRecord, RpcError> {
        record.mode = Mode::Lower;
        Ok(record)
    }
}

struct Refuser;

impl Failing for Refuser {
    fn fail(&self) -> Result<(), FailError> {
        Err(FailError::SelfError {
            message: "refused by itself".to_string(),
        })
    }
}

/// A raw Wire 2 call to one of the described wagons above, which are both at
/// version 1.0.0: a described provider takes the interface header with its
/// version.
fn raw(base: &str, interface: &str, method: &str, args: Value) -> Value {
    let text = reqwest::blocking::Client::new()
        .post(format!("{base}/_caravan/rpc/{interface}/{method}"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", format!("{interface}@1.0.0"))
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a raw call")
        .text()
        .expect("a body");
    serde_json::from_str(&text).expect("JSON")
}

fn main() {
    provide::<dyn SelfApi>(Arc::new(Echo));
    provide::<dyn Failing>(Arc::new(Refuser));
    let base = loopback::serve::<dyn SelfApi>();
    let failing = loopback::serve::<dyn Failing>();

    // The interface is `Self` on the wire, and its metadata says so.
    assert_eq!(
        wagon_metadata("Self").map(|m| (m.interface_name, m.version)),
        Some(("Self", Some("1.0.0")))
    );
    let answer = raw(
        &base,
        "Self",
        "self",
        json!({"self": {"self": "a", "crate": "b", "super": "c", "mode": "Self"}}),
    );
    assert_eq!(
        answer,
        json!({"ok": true, "result": {"self": "a", "crate": "b", "super": "c", "mode": "self"}})
    );

    let api = client_with::<dyn SelfApi>(ClientOptions::new().url(&base)).expect("the client");
    let record = SelfRecord {
        self_: "x".to_string(),
        crate_: "y".to_string(),
        super_: "z".to_string(),
        mode: Mode::Upper,
    };
    let back = api.self_(record.clone()).expect("a remote call");
    assert_eq!(back.self_, "x");
    assert_eq!(back.mode, Mode::Lower);

    // The declared error `Self`: its code on the wire, its variant in Rust.
    let answer = raw(&failing, "Failing", "fail", json!({}));
    assert_eq!(
        answer,
        json!({"ok": false, "error": {"code": "Self", "message": "refused by itself"}})
    );
    let client = client_with::<dyn Failing>(ClientOptions::new().url(&failing)).expect("the client");
    match client.fail() {
        Err(FailError::SelfError { message }) => assert_eq!(message, "refused by itself"),
        other => panic!("expected the declared error, got {other:?}"),
    }
}
