//! Values at the edges of the wire's numbers, through a real described wagon
//! and a bare one.
//!
//! - An argument the description allows and the Rust type cannot hold is
//!   refused `400 bad-argument` (every leaf type and position:
//!   `interface_matrix.rs`); one beyond the wire's integers is refused the
//!   same way.
//! - A result or a declared error's details that the provider's Rust type
//!   holds and the wire cannot (`u64::MAX`, `i64::MIN`, NaN, an infinity) is
//!   never sent: the call fails `500 internal`, with a wire error body.
//! - An `f32` result is sent as the `f64` it widens to.
//! - A caller whose Rust type cannot hold a result fails the call as a
//!   decoding failure, not with a wrong value.
//! - A bare wagon's `#[default(json = "…")]` is not checked against its type
//!   at build time; one its type cannot hold fails the call `500 internal`,
//!   naming the parameter, and the server goes on serving.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::{Arc, OnceLock};

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, WagonError, client_with, provide, wagon};
use serde_json::{Value, json};

#[derive(Debug, WagonError)]
pub enum CountError {
    TooMany { message: String, details: u64 },
    Other(RpcError),
}

#[wagon(description = "trybuild/descriptions/wire-values.interface.json")]
pub trait Values: Send + Sync {
    fn echo(&self, v: i64) -> Result<i64, RpcError>;
    fn small(&self) -> Result<u8, RpcError>;
    fn huge(&self) -> Result<u64, RpcError>;
    fn lowest(&self) -> Result<i64, RpcError>;
    fn nan(&self) -> Result<f64, RpcError>;
    fn infinite(&self) -> Result<f32, RpcError>;
    fn tenth(&self) -> Result<f32, RpcError>;
    fn count(&self) -> Result<(), CountError>;
}

struct Provider;

impl Values for Provider {
    fn echo(&self, v: i64) -> Result<i64, RpcError> {
        Ok(v)
    }
    fn small(&self) -> Result<u8, RpcError> {
        Ok(255)
    }
    fn huge(&self) -> Result<u64, RpcError> {
        Ok(u64::MAX)
    }
    fn lowest(&self) -> Result<i64, RpcError> {
        Ok(i64::MIN)
    }
    fn nan(&self) -> Result<f64, RpcError> {
        Ok(f64::NAN)
    }
    fn infinite(&self) -> Result<f32, RpcError> {
        Ok(f32::INFINITY)
    }
    fn tenth(&self) -> Result<f32, RpcError> {
        Ok(0.1)
    }
    fn count(&self) -> Result<(), CountError> {
        Err(CountError::TooMany {
            message: "too many".to_string(),
            details: u64::MAX,
        })
    }
}

/// A wagon with no description: nothing checks its defaults at build time.
#[wagon]
pub trait Loose: Send + Sync {
    fn take(&self, #[default(json = "300")] v: u8) -> Result<u8, RpcError>;
    fn huge(&self) -> Result<u64, RpcError>;
}

impl Loose for Provider {
    fn take(&self, v: u8) -> Result<u8, RpcError> {
        Ok(v)
    }
    fn huge(&self) -> Result<u64, RpcError> {
        Ok(u64::MAX)
    }
}

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        // SAFETY: called before any other thread of this process starts.
        unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
        provide::<dyn Values>(Arc::new(Provider));
        provide::<dyn Loose>(Arc::new(Provider));
        let mounted = Mount::new()
            .interface::<dyn Values>()
            .interface::<dyn Loose>()
            .build()
            .expect("the serving checks pass");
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
    })
}

/// A raw call: the status and the body.
fn call(iface: &str, method: &str, args: Value) -> (u16, Value) {
    // A described provider is named with its version; a bare one is not.
    let identity = if iface == "Values" { "Values@1.0.0" } else { iface };
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/{iface}/{method}", base()))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", identity)
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a call");
    let status = response.status().as_u16();
    (status, support::answer(status, &response.bytes().expect("a body")))
}

/// The status and the error code of a call that fails.
fn refused(iface: &str, method: &str, args: Value) -> (u16, String) {
    let (status, body) = call(iface, method, args);
    assert_eq!(body["ok"], false, "{method}: {body}");
    (status, body["error"]["code"].as_str().expect("a code").to_string())
}

#[test]
fn an_integer_beyond_the_wire_is_a_bad_argument() {
    assert_eq!(
        call("Values", "echo", json!({ "v": 9007199254740991_i64 })),
        (200, json!({ "ok": true, "result": 9007199254740991_i64 }))
    );
    for v in [json!(9007199254740992_i64), json!(-9007199254740992_i64), json!(1e300)] {
        assert_eq!(
            refused("Values", "echo", json!({ "v": v })),
            (400, "bad-argument".to_string()),
            "{v}"
        );
    }
}

#[test]
fn a_result_the_wire_cannot_carry_fails_the_call() {
    for method in ["huge", "lowest", "nan", "infinite"] {
        assert_eq!(
            refused("Values", method, json!({})),
            (500, "internal".to_string()),
            "{method}"
        );
    }
    // The same in a wagon with no description: the codec is the same.
    assert_eq!(refused("Loose", "huge", json!({})), (500, "internal".to_string()));
}

#[test]
fn details_the_wire_cannot_carry_fail_the_call() {
    assert_eq!(refused("Values", "count", json!({})), (500, "internal".to_string()));
}

#[test]
fn an_f32_result_is_the_f64_it_widens_to() {
    assert_eq!(
        call("Values", "tenth", json!({})),
        (200, json!({ "ok": true, "result": 0.1_f32 as f64 }))
    );
}

#[test]
fn a_bare_default_its_type_cannot_hold_fails_the_call_and_serving_goes_on() {
    let (status, body) = call("Loose", "take", json!({}));
    assert_eq!((status, &body["error"]["code"]), (500, &json!("internal")), "{body}");
    let message = body["error"]["message"].as_str().expect("a message");
    assert!(
        message.starts_with("the default of parameter \"v\" of take is not a value of its Rust type:"),
        "{message}"
    );
    assert_eq!(
        call("Loose", "take", json!({ "v": 7 })),
        (200, json!({ "ok": true, "result": 7 }))
    );
}

/// A one-shot peer that answers `body` and returns.
fn peer(body: Value) -> String {
    let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
    let url = format!("http://{}", listener.local_addr().expect("address"));
    std::thread::spawn(move || {
        let (mut stream, _) = listener.accept().expect("a connection");
        let mut buf = Vec::new();
        let mut chunk = [0u8; 4096];
        while !buf.windows(4).any(|w| w == b"\r\n\r\n") {
            let n = stream.read(&mut chunk).expect("read");
            if n == 0 {
                return;
            }
            buf.extend_from_slice(&chunk[..n]);
        }
        let text = body.to_string();
        let response = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{text}",
            text.len()
        );
        stream.write_all(response.as_bytes()).expect("write");
    });
    url
}

#[test]
fn a_result_the_callers_type_cannot_hold_fails_the_call() {
    // The settings are read once per process: set them first.
    base();
    let url = peer(json!({ "ok": true, "result": 300 }));
    let client = client_with::<ValuesHttpClient>(ClientOptions::new().url(&url)).expect("the client");
    match client.small_call().send() {
        Err(RpcError::Transport(e)) => {
            assert!(e.message.starts_with("failed to decode result:"), "{e:?}");
        }
        other => panic!("{other:?}"),
    }
}
