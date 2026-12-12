//! A declared error's details are decoded from their text as it arrived, so
//! each number keeps its token (`wire/interface.md`: details that decode as
//! the declared type give the typed error).
//!
//! The tokens `-0`, `0`, `-0.0` and `-0e0`, at an integer and at a number, in
//! every position of the details: the details themselves, a nullable element
//! (details themselves are never nullable), in a list, in a map, in a
//! struct's field, and nested (a struct in a map in a list). At an integer, `-0` and `0` are integer tokens, the integer 0, and
//! give the typed error; `-0.0` and `-0e0` are not, and give the catch-all. At
//! a number, every token gives the typed error, with its sign of zero.
//!
//! The caller paths: a caller generated from a description
//! (`include_interface!`, asynchronous) and hand-written `#[derive(WagonError)]`
//! errors on wagons without a description, synchronous and asynchronous; over
//! HTTP, and over the function (Lambda Function URL) dispatch, signed, in a
//! fresh process whose peer table names the function.
//!
//! `RpcRemoteError::details` keeps its `serde_json::Value`, which holds the
//! token `-0` as the float negative zero; an error built from an `RpcError`
//! by hand (`From<RpcError>`) decodes from that value, as before.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::collections::BTreeMap;
use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::{Arc, Mutex};

use async_trait::async_trait;
use caravan_rpc::{
    ClientOptions, RpcError, RpcRemoteError, WagonError, WireShape, client_with, wagon,
};
use serde::{Deserialize, Serialize};
use serde_json::Value;

mod generated {
    caravan_rpc::include_interface!("trybuild/descriptions/details-tokens.interface.json");
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct IBox {
    pub v: i64,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct NBox {
    pub v: f64,
}

/// The same declared errors, written by hand.
#[derive(Debug, WagonError)]
pub enum Written {
    I { message: String, details: i64 },
    IOpt { message: String, details: Vec<Option<i64>> },
    IList { message: String, details: Vec<i64> },
    IMap { message: String, details: BTreeMap<String, i64> },
    IStruct { message: String, details: IBox },
    INest { message: String, details: Vec<BTreeMap<String, IBox>> },
    N { message: String, details: f64 },
    NOpt { message: String, details: Vec<Option<f64>> },
    NList { message: String, details: Vec<f64> },
    NMap { message: String, details: BTreeMap<String, f64> },
    NStruct { message: String, details: NBox },
    NNest { message: String, details: Vec<BTreeMap<String, NBox>> },
    Other(RpcError),
}

#[wagon]
pub trait WrittenSync: Send + Sync {
    fn fail(&self) -> Result<(), Written>;
}

#[wagon]
#[async_trait]
pub trait WrittenAsync: Send + Sync {
    async fn fail(&self) -> Result<(), Written>;
}

/// The declared errors: the code, whether its number is an integer, and the
/// details with the token in its place.
const CODES: [(&str, bool, &str); 12] = [
    ("I", true, "T"),
    ("IOpt", true, "[T,null]"),
    ("IList", true, "[T]"),
    ("IMap", true, "{\"k\":T}"),
    ("IStruct", true, "{\"v\":T}"),
    ("INest", true, "[{\"k\":{\"v\":T}}]"),
    ("N", false, "T"),
    ("NOpt", false, "[T,null]"),
    ("NList", false, "[T]"),
    ("NMap", false, "{\"k\":T}"),
    ("NStruct", false, "{\"v\":T}"),
    ("NNest", false, "[{\"k\":{\"v\":T}}]"),
];

/// The tokens, and the number each is at a number: its sign of zero kept.
const TOKENS: [(&str, f64); 4] = [("-0", -0.0), ("0", 0.0), ("-0.0", -0.0), ("-0e0", -0.0)];

/// What a call gave: the declared error's code and the one number of its
/// details, or the catch-all's remote error.
#[derive(Debug)]
enum Got {
    Typed(&'static str, f64),
    Generic(RpcRemoteError),
}

fn written(error: Written) -> Got {
    match error {
        Written::I { details, .. } => Got::Typed("I", details as f64),
        Written::IOpt { details, .. } => Got::Typed("IOpt", details[0].expect("a value") as f64),
        Written::IList { details, .. } => Got::Typed("IList", details[0] as f64),
        Written::IMap { details, .. } => Got::Typed("IMap", details["k"] as f64),
        Written::IStruct { details, .. } => Got::Typed("IStruct", details.v as f64),
        Written::INest { details, .. } => Got::Typed("INest", details[0]["k"].v as f64),
        Written::N { details, .. } => Got::Typed("N", details),
        Written::NOpt { details, .. } => Got::Typed("NOpt", details[0].expect("a value")),
        Written::NList { details, .. } => Got::Typed("NList", details[0]),
        Written::NMap { details, .. } => Got::Typed("NMap", details["k"]),
        Written::NStruct { details, .. } => Got::Typed("NStruct", details.v),
        Written::NNest { details, .. } => Got::Typed("NNest", details[0]["k"].v),
        Written::Other(RpcError::Remote(remote)) => Got::Generic(remote),
        Written::Other(other) => panic!("not a remote error: {other:?}"),
    }
}

fn generated(error: generated::FailError) -> Got {
    use generated::FailError as E;
    match error {
        E::I { details, .. } => Got::Typed("I", details as f64),
        E::IOpt { details, .. } => Got::Typed("IOpt", details[0].expect("a value") as f64),
        E::IList { details, .. } => Got::Typed("IList", details[0] as f64),
        E::IMap { details, .. } => Got::Typed("IMap", details["k"] as f64),
        E::IStruct { details, .. } => Got::Typed("IStruct", details.v as f64),
        E::INest { details, .. } => Got::Typed("INest", details[0]["k"].v as f64),
        E::N { details, .. } => Got::Typed("N", details),
        E::NOpt { details, .. } => Got::Typed("NOpt", details[0].expect("a value")),
        E::NList { details, .. } => Got::Typed("NList", details[0]),
        E::NMap { details, .. } => Got::Typed("NMap", details["k"]),
        E::NStruct { details, .. } => Got::Typed("NStruct", details.v),
        E::NNest { details, .. } => Got::Typed("NNest", details[0]["k"].v),
        E::Other(RpcError::Remote(remote)) => Got::Generic(remote),
        E::Other(other) => panic!("not a remote error: {other:?}"),
    }
}

/// The body the peer answers next.
static BODY: Mutex<String> = Mutex::new(String::new());

/// A peer on `port` (`0` for any) that answers every request with [`BODY`],
/// read when the request has arrived. Returns its URL.
fn peer(port: u16) -> String {
    let listener = TcpListener::bind(("127.0.0.1", port)).expect("bind");
    let url = format!("http://{}", listener.local_addr().expect("address"));
    std::thread::spawn(move || {
        for stream in listener.incoming() {
            let Ok(mut stream) = stream else { continue };
            let mut buf = Vec::new();
            let mut chunk = [0u8; 4096];
            // The head, then the body its Content-Length announces.
            let head_end = loop {
                if let Some(at) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                    break at + 4;
                }
                let n = stream.read(&mut chunk).expect("read");
                if n == 0 {
                    break buf.len();
                }
                buf.extend_from_slice(&chunk[..n]);
            };
            let head = String::from_utf8_lossy(&buf[..head_end]).to_ascii_lowercase();
            let length: usize = head
                .lines()
                .find_map(|l| l.strip_prefix("content-length:"))
                .and_then(|v| v.trim().parse().ok())
                .unwrap_or(0);
            while buf.len() < head_end + length {
                let n = stream.read(&mut chunk).expect("read");
                if n == 0 {
                    break;
                }
                buf.extend_from_slice(&chunk[..n]);
            }
            let body = BODY.lock().unwrap().clone();
            let response = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            let _ = stream.write_all(response.as_bytes());
        }
    });
    url
}

/// Each caller path: a name, and a call through it that returns what it got.
type Path = (&'static str, Box<dyn Fn() -> Got>);

fn paths(options: impl Fn() -> ClientOptions + 'static) -> Vec<Path> {
    let runtime = Arc::new(
        tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("runtime"),
    );
    let options = Arc::new(options);
    let mut out: Vec<Path> = Vec::new();
    {
        let options = options.clone();
        out.push((
            "hand-written, sync, call builder",
            Box::new(move || {
                let client = client_with::<WrittenSyncHttpClient>(options()).expect("the client");
                written(client.fail_call().send().expect_err("an error"))
            }),
        ));
    }
    {
        let options = options.clone();
        out.push((
            "hand-written, sync, trait method",
            Box::new(move || {
                let client = client_with::<dyn WrittenSync>(options()).expect("the client");
                written(client.fail().expect_err("an error"))
            }),
        ));
    }
    {
        let (options, runtime) = (options.clone(), runtime.clone());
        out.push((
            "hand-written, async, call builder",
            Box::new(move || {
                let client = client_with::<WrittenAsyncHttpClient>(options()).expect("the client");
                written(runtime.block_on(client.fail_call().send()).expect_err("an error"))
            }),
        ));
    }
    {
        let (options, runtime) = (options.clone(), runtime.clone());
        out.push((
            "generated, async, call builder",
            Box::new(move || {
                let client = client_with::<generated::DetailsTokensHttpClient>(options())
                    .expect("the client");
                generated(runtime.block_on(client.fail_call().send()).expect_err("an error"))
            }),
        ));
    }
    {
        let (options, runtime) = (options.clone(), runtime.clone());
        out.push((
            "generated, async, trait method",
            Box::new(move || {
                let client =
                    client_with::<dyn generated::DetailsTokens>(options()).expect("the client");
                generated(runtime.block_on(client.fail()).expect_err("an error"))
            }),
        ));
    }
    out
}

/// Every code, token and path: the outcome the caller contract states.
fn every_case(paths: &[Path]) -> usize {
    let mut cases = 0;
    let mut faults = Vec::new();
    for (code, integer, shape) in CODES {
        for (token, number) in TOKENS {
            let details = shape.replace('T', token);
            *BODY.lock().unwrap() = format!(
                "{{\"ok\":false,\"error\":{{\"code\":\"{code}\",\"message\":\"m\",\"details\":{details}}}}}"
            );
            let typed = !integer || matches!(token, "-0" | "0");
            for (name, call) in paths {
                cases += 1;
                let got = call();
                let ok = match (&got, typed) {
                    (Got::Typed(c, v), true) => {
                        let want = if integer { 0.0 } else { number };
                        *c == code && v.to_bits() == want.to_bits()
                    }
                    (Got::Generic(remote), false) => {
                        remote.code == code
                            && remote.message == "m"
                            && remote.details == Some(serde_json::from_str::<Value>(&details).unwrap())
                    }
                    _ => false,
                };
                if !ok {
                    faults.push(format!("{name}: {code} {details}: got {got:?}, typed expected: {typed}"));
                }
            }
        }
    }
    assert!(faults.is_empty(), "{} wrong outcomes:\n{}", faults.len(), faults.join("\n"));
    cases
}

#[test]
fn over_http_each_token_reaches_the_arm_its_type_states() {
    let url = peer(0);
    let paths = paths(move || ClientOptions::new().url(url.clone()));
    let cases = every_case(&paths);
    assert_eq!(cases, 12 * 4 * 5);
}

#[test]
fn over_the_function_dispatch_each_token_reaches_the_arm_its_type_states() {
    const TEST: &str = "over_the_function_dispatch_each_token_reaches_the_arm_its_type_states";
    if support::child(TEST) {
        // The peer the table names, in this process, which sets each body.
        let port: u16 = std::env::var("DETAILS_TOKENS_PORT").unwrap().parse().unwrap();
        peer(port);
        let paths = paths(ClientOptions::new);
        let cases = every_case(&paths);
        assert_eq!(cases, 12 * 4 * 5);
        return;
    }
    let port = support::free_port();
    let url = format!("http://127.0.0.1:{port}");
    let peers = format!(
        r#"{{"WrittenSync":{{"mode":"function","url":"{url}"}},"WrittenAsync":{{"mode":"function","url":"{url}"}},"DetailsTokens":{{"mode":"function","url":"{url}"}}}}"#
    );
    let out = support::spawn(
        TEST,
        &[
            ("CARAVAN_RPC_PEERS", &peers),
            ("DETAILS_TOKENS_PORT", &port.to_string()),
            ("AWS_EC2_METADATA_DISABLED", "true"),
            ("AWS_REGION", "us-east-1"),
            ("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE"),
            ("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"),
        ],
    );
    support::assert_exit(&out, 0);
}

/// An error built by hand from an `RpcError` decodes its details from the
/// public `serde_json::Value`, which holds `-0` as the float negative zero:
/// at an integer that is no integer, as before; at a number it is negative
/// zero.
#[test]
fn an_error_built_from_an_rpc_error_decodes_the_value() {
    let remote = |code: &str, details: &str| {
        RpcError::Remote(RpcRemoteError::with_details(
            code,
            "m",
            serde_json::from_str(details).unwrap(),
        ))
    };
    assert!(matches!(written(Written::from(remote("I", "-0"))), Got::Generic(_)));
    assert!(matches!(written(Written::from(remote("I", "0"))), Got::Typed("I", v) if v == 0.0));
    assert!(
        matches!(written(Written::from(remote("N", "-0"))), Got::Typed("N", v) if v.to_bits() == (-0.0f64).to_bits())
    );
}
