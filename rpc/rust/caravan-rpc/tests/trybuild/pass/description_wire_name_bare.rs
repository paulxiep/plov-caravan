// `#[wire(name = "...")]` on a parameter of a wagon with no description: the
// wire name is used all the same, since a bare interface has no file that
// could state it. A bare wagon's method keeps its Rust name: the macro reads
// no attribute of a bare wagon's method, which an attribute macro of the
// author's may use.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::{Value, json};

#[wagon]
pub trait Plain: Send + Sync {
    fn self_(&self, #[wire(name = "super")] super_: String) -> Result<String, RpcError>;
}

struct Provider;

impl Plain for Provider {
    fn self_(&self, super_: String) -> Result<String, RpcError> {
        Ok(format!("got {super_}"))
    }
}

fn main() {
    provide::<dyn Plain>(Arc::new(Provider));
    let base = loopback::serve::<dyn Plain>();
    let text = reqwest::blocking::Client::new()
        .post(format!("{base}/_caravan/rpc/Plain/self_"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Plain")
        .body(json!({"args": {"super": "s"}}).to_string())
        .send()
        .expect("a raw call")
        .text()
        .expect("a body");
    let answer: Value = serde_json::from_str(&text).expect("JSON");
    assert_eq!(answer, json!({"ok": true, "result": "got s"}));

    let plain = client_with::<dyn Plain>(ClientOptions::new().url(&base)).expect("the client");
    assert_eq!(plain.self_("t".to_string()).expect("a remote call"), "got t");
}
