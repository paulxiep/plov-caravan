//! What the two borrowed-defaults tests share: the types the rows name, the
//! provider, the server, and how a returned value is compared.

#![allow(dead_code)]

use std::net::TcpListener;

use caravan_rpc::RpcError;
use caravan_rpc::codec::to_wire_value;
use caravan_rpc::mount::Mount;
use caravan_rpc::WireShape;
use serde::{Deserialize, Serialize};
use serde_json::Value;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Filter {
    pub active: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "snake_case")]
pub enum Shade {
    Light,
    DarkGray,
}

pub struct Provider;

/// What a call returned, as Serde writes it.
pub fn got<T: Serialize>(result: Result<T, RpcError>) -> Value {
    to_wire_value(&result.expect("the call")).expect("a wire value")
}

/// The JSON `text` as Serde writes the owned value it decodes to: when the
/// owned type holds a `Vec<u8>` (`owned`, the type's tokens, says), each
/// base64 string is that list of integers.
pub fn expected(text: &str, owned: &str) -> Value {
    fn serde_form(value: Value, bytes: bool) -> Value {
        match value {
            Value::String(s) if bytes => {
                Value::from(caravan_rpc::codec::decode_base64_strict(&s).expect("base64"))
            }
            Value::Array(items) => {
                Value::Array(items.into_iter().map(|v| serde_form(v, bytes)).collect())
            }
            other => other,
        }
    }
    let bytes = owned.replace(' ', "").contains("Vec<u8>");
    serde_form(serde_json::from_str(text).expect("JSON"), bytes)
}

/// Serve the interfaces `mount` names, with no authentication, and return
/// the URL. Call once per process, before any other thread starts.
pub fn serve(mount: Mount) -> String {
    // SAFETY: called before any other thread of this process starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    let mounted = mount.build().expect("the serving checks pass");
    let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
    let port = listener.local_addr().expect("address").port();
    listener.set_nonblocking(true).expect("non-blocking");
    std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("runtime");
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).expect("listener");
            axum::serve(listener, mounted.routes::<()>()).await.expect("serve");
        });
    });
    format!("http://127.0.0.1:{port}")
}
