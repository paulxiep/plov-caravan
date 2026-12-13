// A hand-written provider of the shared reserved-names description: `self`, a
// name Rust cannot spell, as a method and as a parameter, through
// `#[wire(name = "...")]`, beside `self_` and `from_`, which keep their own
// names on the wire. Rust code uses the Rust names; the wire carries exactly
// the described ones.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::{Value, json};

#[wagon(
    description = "../../../../../../conformance/wire/testdata/canonical/accept/reserved-names.interface.json"
)]
pub trait Names: Send + Sync {
    fn call(&self, #[wire(name = "self")] self_: String, cls: bool) -> Result<String, RpcError>;
    fn r#move(&self, from: String, to: String) -> Result<String, RpcError>;
    fn put(&self, self_: i64, from_: String) -> Result<String, RpcError>;
    #[wire(name = "self")]
    fn self_(&self) -> Result<String, RpcError>;
}

struct Provider;

impl Names for Provider {
    fn call(&self, self_: String, cls: bool) -> Result<String, RpcError> {
        Ok(format!("call {self_} {cls}"))
    }
    fn r#move(&self, from: String, to: String) -> Result<String, RpcError> {
        Ok(format!("move {from} {to}"))
    }
    fn put(&self, self_: i64, from_: String) -> Result<String, RpcError> {
        Ok(format!("put {self_} {from_}"))
    }
    fn self_(&self) -> Result<String, RpcError> {
        Ok("self".to_string())
    }
}

/// A raw Wire 2 call, so that the names on the wire are the test's own. A
/// described provider takes the interface header with its version.
fn post(base: &str, method: &str, args: Value) -> (u16, Value) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{base}/_caravan/rpc/Names/{method}"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Names@1.0.0")
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    let body: Value = serde_json::from_str(&response.text().expect("a body")).unwrap_or(Value::Null);
    (status, body)
}

fn main() {
    provide::<dyn Names>(Arc::new(Provider));
    let base = loopback::serve::<dyn Names>();

    // The wire: `self` and `self_` are two names, each its own.
    assert_eq!(
        post(&base, "self", json!({})),
        (200, json!({"ok": true, "result": "self"}))
    );
    assert_eq!(post(&base, "self_", json!({})).0, 404);
    assert_eq!(
        post(&base, "call", json!({"self": "a", "cls": true})),
        (200, json!({"ok": true, "result": "call a true"}))
    );
    let (status, body) = post(&base, "call", json!({"self_": "a", "cls": true}));
    assert_eq!(status, 400, "{body}");
    assert_eq!(body["error"]["code"], "bad-argument");
    assert_eq!(
        post(&base, "put", json!({"self_": 7, "from_": "b"})),
        (200, json!({"ok": true, "result": "put 7 b"}))
    );
    assert_eq!(
        post(&base, "move", json!({"from": "x", "to": "y"})),
        (200, json!({"ok": true, "result": "move x y"}))
    );

    // The client: Rust names in Rust, described names on the wire.
    let names = client_with::<dyn Names>(ClientOptions::new().url(&base)).expect("the client");
    assert_eq!(names.self_().expect("self"), "self");
    assert_eq!(names.call("c".to_string(), false).expect("call"), "call c false");
    assert_eq!(names.put(1, "f".to_string()).expect("put"), "put 1 f");
    assert_eq!(names.r#move("p".to_string(), "q".to_string()).expect("move"), "move p q");

    // The call builders, named after the Rust methods.
    let wire = client_with::<NamesHttpClient>(ClientOptions::new().url(&base)).expect("the wire client");
    assert_eq!(wire.self__call().send().expect("self"), "self");
    assert_eq!(wire.call_call("d".to_string(), true).send().expect("call"), "call d true");
}
