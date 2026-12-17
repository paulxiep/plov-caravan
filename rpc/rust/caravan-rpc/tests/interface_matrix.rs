//! Every leaf type a described wagon accepts, in every position, by every way
//! a value arrives: what goes on the wire is what the description says.
//!
//! One described wagon per leaf type (`tests/matrix/*.interface.json`, each
//! the export of its trait). Each holds the leaf in every position a
//! signature can put it: the parameter or result itself, `Option`, `Vec`,
//! `Option<Vec>`, `HashMap`, `BTreeMap`, a map in a list, `Box`, and the
//! fields of a struct (plain, omittable, nullable, a list, a map, a nested
//! struct, a struct in a list, a struct in a map, `Box`). For each place it
//! checks each way a value arrives:
//!
//! - sent: the provider decodes the description's JSON, and the generated
//!   caller sends it, byte for byte as JSON;
//! - left out: the provider fills in the description's default, and the
//!   caller sends nothing;
//! - as a result: the provider answers the description's JSON, and the caller
//!   decodes it;
//! - as a declared error's details: likewise, into the declared variant.
//!
//! A value the description allows but the Rust type cannot hold (`256` for a
//! `u8`, `1e+40` for an `f32`) is refused `400 bad-argument` in every place;
//! no call is answered `500`. The leaf types are checked against the
//! `WireType` implementations in `src/interface/shape.rs`, and the cells are
//! counted, so a leaf type or a position added later is not silently left
//! out. A `Vec<u8>` is bytes only in a parameter or a result, so `u8` has no
//! position in a list; the places where a `Vec<u8>` is refused, and the
//! defaults a Rust type cannot hold, are compile-fail cases
//! (`tests/trybuild/fail/description_bytes_serde_*.rs`,
//! `description_default_beyond_type.rs`).

#![cfg(all(feature = "client", feature = "server"))]
#![allow(clippy::too_many_arguments)]

mod support;

use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::io::{Read, Write};
use std::net::TcpListener;
use std::path::Path;
use std::sync::{Arc, Mutex, OnceLock};

use caravan_rpc::__macro_support::export::export_to;
use caravan_rpc::codec::{from_wire_str, to_wire_value};
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

/// The enum leaf.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "snake_case")]
pub enum Shade {
    Light,
    DarkGray,
}

/// The struct leaf.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Leaf {
    pub n: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub note: Option<String>,
}

/// The positions a signature can put a leaf in, by method name.
const SIGNATURE: [&str; 8] = [
    "plain", "opt", "list", "opt_list", "hash", "tree", "deep", "boxed",
];

/// The fields of the struct that holds a leaf in every field position.
const FIELDS: [&str; 9] = ["a", "b", "c", "d", "e", "f", "g", "h", "i"];

/// The signature positions a declared error's details can be (details are
/// never nullable).
const DETAILS: [&str; 6] = ["plain", "list", "hash", "tree", "deep", "boxed"];

/// The value `leaf` in the signature position `shape`, as JSON. `whole` is
/// the struct with a field in each field position; `lists` says whether it
/// has the list field `d`.
fn compose(shape: &str, leaf: &Value, lists: bool) -> Value {
    if shape == "whole" && !lists {
        let mut whole = compose(shape, leaf, true);
        whole.as_object_mut().expect("a struct").remove("d");
        return whole;
    }
    match shape {
        "plain" | "opt" | "boxed" => leaf.clone(),
        "list" | "opt_list" => json!([leaf]),
        "hash" | "tree" => json!({ "k": leaf }),
        "deep" => json!([{ "k": leaf }]),
        "whole" => json!({
            "a": leaf,
            "b": leaf,
            "c": leaf,
            "d": [leaf],
            "e": { "k": leaf },
            "f": { "v": leaf },
            "g": [{ "v": leaf }],
            "h": { "k": { "v": leaf } },
            "i": leaf,
        }),
        other => panic!("no position {other}"),
    }
}

/// The error code a details position is declared under.
fn code(shape: &str) -> &'static str {
    match shape {
        "plain" => "Plain",
        "list" => "List",
        "hash" => "Hash",
        "tree" => "Tree",
        "deep" => "Deep",
        "boxed" => "Boxed",
        "whole" => "Whole",
        other => panic!("no details position {other}"),
    }
}

/// The cells checked, by the way the value arrived.
#[derive(Default, Debug)]
pub struct Tally {
    sent: usize,
    left_out: usize,
    result: usize,
    details: usize,
    refused: usize,
    leaves: Vec<&'static str>,
}

impl Tally {
    fn cells(&self) -> usize {
        self.sent + self.left_out + self.result + self.details
    }
}

// ---------------------------------------------------------------------------
// The wire: raw calls, and a peer that records what the caller sends
// ---------------------------------------------------------------------------

/// A raw call: the status and the body.
fn raw(base: &str, iface: &str, method: &str, args: Value) -> (u16, Value) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{base}/_caravan/rpc/{iface}/{method}"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", format!("{iface}@1.0.0"))
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    let body = support::answer(status, &response.bytes().expect("a body"));
    assert_ne!(status, 500, "{iface}.{method} {args}: {body}");
    (status, body)
}

/// A peer that answers each request with the reply set last and keeps each
/// request's body: what a generated caller sends, and what it makes of a
/// given answer.
struct Peer {
    url: String,
    reply: Arc<Mutex<String>>,
    requests: Arc<Mutex<Vec<Value>>>,
}

impl Peer {
    fn start() -> Peer {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let url = format!("http://{}", listener.local_addr().expect("address"));
        let reply = Arc::new(Mutex::new(String::new()));
        let requests = Arc::new(Mutex::new(Vec::new()));
        let (r, q) = (reply.clone(), requests.clone());
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let Ok(mut stream) = stream else { continue };
                let Some(body) = read_request(&mut stream) else {
                    continue;
                };
                q.lock()
                    .expect("requests")
                    .push(serde_json::from_slice(&body).expect("a JSON request"));
                let text = r.lock().expect("reply").clone();
                let response = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{text}",
                    text.len()
                );
                let _ = stream.write_all(response.as_bytes());
            }
        });
        Peer {
            url,
            reply,
            requests,
        }
    }

    fn answer(&self, body: Value) {
        *self.reply.lock().expect("reply") = body.to_string();
    }

    /// The `args` of the last request.
    fn last_args(&self) -> Value {
        let requests = self.requests.lock().expect("requests");
        requests.last().expect("a request")["args"].clone()
    }
}

/// One HTTP/1.1 request's body.
fn read_request(stream: &mut std::net::TcpStream) -> Option<Vec<u8>> {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 8192];
    loop {
        if let Some(end) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            let head = String::from_utf8_lossy(&buf[..end]).to_ascii_lowercase();
            let length: usize = head
                .lines()
                .find_map(|l| l.strip_prefix("content-length:"))
                .and_then(|v| v.trim().parse().ok())
                .unwrap_or(0);
            if buf.len() >= end + 4 + length {
                return Some(buf[end + 4..end + 4 + length].to_vec());
            }
        }
        let n = stream.read(&mut chunk).ok()?;
        if n == 0 {
            return None;
        }
        buf.extend_from_slice(&chunk[..n]);
    }
}

fn ok(result: &Value) -> Value {
    json!({ "ok": true, "result": result })
}

fn failed(code: &str, details: &Value) -> Value {
    json!({ "ok": false, "error": { "code": code, "message": "m", "details": details } })
}

/// The default the committed description states for `method`'s parameter.
fn file_default(description: &Value, method: &str) -> Value {
    description["methods"]
        .as_array()
        .expect("methods")
        .iter()
        .find(|m| m["name"] == method)
        .unwrap_or_else(|| panic!("method {method}"))["params"][0]["default"]
        .clone()
}

fn committed(file: &str) -> (Vec<u8>, Value) {
    let path = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests").join(file);
    let bytes = std::fs::read(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()));
    let value = serde_json::from_slice(&bytes).expect("a JSON description");
    (bytes, value)
}

/// The export of `T` is the committed file, byte for byte.
fn exports_as_committed<T: ?Sized + caravan_rpc::__macro_support::export::Described>(file: &str) {
    let (bytes, _) = committed(file);
    let dir = tempfile::tempdir().expect("a temporary directory");
    let path = dir.path().join("out.interface.json");
    export_to::<T>(&path, Some("1.0.0")).expect("the export");
    let written = std::fs::read(&path).expect("the exported file");
    assert!(
        written == bytes,
        "{file}: the export differs from the committed file\n--- exported\n{}",
        String::from_utf8_lossy(&written)
    );
}

// ---------------------------------------------------------------------------
// One wagon per leaf type
// ---------------------------------------------------------------------------

/// How many positions a call in `shape` checks: one, or each field.
fn positions(shape: &str, lists: bool) -> usize {
    match (shape, lists) {
        ("whole", true) => FIELDS.len(),
        ("whole", false) => FIELDS.len() - 1,
        _ => 1,
    }
}

/// The signature positions, sent, left out and as a result, through a raw
/// call and through the generated caller; `typed` makes the caller's calls.
fn signature_cells(
    base: &str,
    iface: &str,
    peer: &Peer,
    description: &Value,
    shapes: &[&str],
    lists: bool,
    lo: &Value,
    hi: &Value,
    bad: &[Value],
    typed: &dyn Fn(&str, Option<Value>) -> Result<Value, String>,
    tally: &mut Tally,
) {
    for &shape in shapes {
        let positions = positions(shape, lists);
        let at = |leaf: &Value| compose(shape, leaf, lists);
        let value = at(lo);
        // Sent, and as a result: the provider decodes the description's
        // JSON and answers it.
        let (status, body) = raw(base, iface, shape, json!({ "v": value }));
        assert_eq!((status, &body), (200, &ok(&value)), "{iface}.{shape} sent");
        // The caller decodes the description's JSON, and sends it back as it
        // came.
        peer.answer(ok(&value));
        let decoded = typed(shape, None).unwrap_or_else(|e| panic!("{iface}.{shape}: {e}"));
        assert_eq!(decoded, value, "{iface}.{shape}: the caller's decoded result");
        typed(shape, Some(decoded)).unwrap_or_else(|e| panic!("{iface}.{shape}: {e}"));
        assert_eq!(
            peer.last_args(),
            json!({ "v": value }),
            "{iface}.{shape}: the caller's request"
        );
        tally.sent += positions;
        tally.result += positions;

        // Left out: the file states the default, the provider fills it in,
        // and the caller sends nothing.
        let default = at(hi);
        assert_eq!(file_default(description, shape), default, "{iface}.{shape}: the file's default");
        let (status, body) = raw(base, iface, shape, json!({}));
        assert_eq!((status, &body), (200, &ok(&default)), "{iface}.{shape} left out");
        peer.answer(ok(&default));
        typed(shape, None).unwrap_or_else(|e| panic!("{iface}.{shape}: {e}"));
        assert_eq!(peer.last_args(), json!({}), "{iface}.{shape}: left out by the caller");
        tally.left_out += positions;

        // A value the description allows and the Rust type cannot hold.
        for b in bad {
            let (status, body) = raw(base, iface, shape, json!({ "v": at(b) }));
            assert_eq!(status, 400, "{iface}.{shape} {b}: {body}");
            assert_eq!(body["error"]["code"], "bad-argument", "{iface}.{shape} {b}");
            tally.refused += positions;
        }
    }
}

/// The details positions: the provider answers the description's JSON, and
/// the caller decodes it into the declared variant.
fn details_cells(
    base: &str,
    iface: &str,
    peer: &Peer,
    lists: bool,
    lo: &Value,
    typed: &dyn Fn(&str, &Value) -> Result<Value, String>,
    tally: &mut Tally,
) {
    let shapes = DETAILS
        .iter()
        .copied()
        .filter(|s| lists || *s != "list")
        .chain(["whole"]);
    for shape in shapes {
        let positions = positions(shape, lists);
        let value = compose(shape, lo, lists);
        let (status, body) = raw(
            base,
            iface,
            "fail",
            json!({ "which": shape, "details": value.to_string() }),
        );
        assert_eq!(
            (status, &body),
            (200, &failed(code(shape), &value)),
            "{iface}: details {shape}"
        );
        peer.answer(failed(code(shape), &value));
        let decoded = typed(shape, &value).unwrap_or_else(|e| panic!("{iface}: details {shape}: {e}"));
        assert_eq!(decoded, value, "{iface}: the caller's details {shape}");
        tally.details += positions;
    }
}

/// The JSON of a Rust value the caller holds, as the codec writes it.
fn written<T: Serialize>(value: &T) -> Value {
    to_wire_value(value).expect("a value the wire carries")
}

/// A leaf wagon's trait, with the list methods or without. Written whole in
/// each arm: the generated code's `self` must come from the same expansion
/// as the methods' receivers.
macro_rules! matrix_trait {
    (true, $iface:tt, $file:tt, [$hi:tt, $hi_list:tt, $hi_map:tt, $hi_deep:tt, $hi_whole:tt]) => {
        #[wagon(name = $iface, description = $file)]
        pub trait Matrix: Send + Sync {
            fn plain(&self, #[default(json = $hi)] v: L) -> Result<L, Fail>;
            fn opt(&self, #[default(json = $hi)] v: Option<L>) -> Result<Option<L>, Fail>;
            fn list(&self, #[default(json = $hi_list)] v: Vec<L>) -> Result<Vec<L>, Fail>;
            fn opt_list(
                &self,
                #[default(json = $hi_list)] v: Option<Vec<L>>,
            ) -> Result<Option<Vec<L>>, Fail>;
            fn hash(
                &self,
                #[default(json = $hi_map)] v: HashMap<String, L>,
            ) -> Result<HashMap<String, L>, Fail>;
            fn tree(
                &self,
                #[default(json = $hi_map)] v: BTreeMap<String, L>,
            ) -> Result<BTreeMap<String, L>, Fail>;
            fn deep(
                &self,
                #[default(json = $hi_deep)] v: Vec<HashMap<String, L>>,
            ) -> Result<Vec<HashMap<String, L>>, Fail>;
            fn boxed(&self, #[default(json = $hi)] v: Box<L>) -> Result<Box<L>, Fail>;
            fn whole(&self, #[default(json = $hi_whole)] v: Holder) -> Result<Holder, Fail>;
            /// Fails with the declared error `which`, its details decoded
            /// from `details`.
            fn fail(&self, which: String, details: String) -> Result<(), Fail>;
        }
    };
    (false, $iface:tt, $file:tt, [$hi:tt, $hi_list:tt, $hi_map:tt, $hi_deep:tt, $hi_whole:tt]) => {
        #[wagon(name = $iface, description = $file)]
        pub trait Matrix: Send + Sync {
            fn plain(&self, #[default(json = $hi)] v: L) -> Result<L, Fail>;
            fn opt(&self, #[default(json = $hi)] v: Option<L>) -> Result<Option<L>, Fail>;
            fn hash(
                &self,
                #[default(json = $hi_map)] v: HashMap<String, L>,
            ) -> Result<HashMap<String, L>, Fail>;
            fn tree(
                &self,
                #[default(json = $hi_map)] v: BTreeMap<String, L>,
            ) -> Result<BTreeMap<String, L>, Fail>;
            fn deep(
                &self,
                #[default(json = $hi_deep)] v: Vec<HashMap<String, L>>,
            ) -> Result<Vec<HashMap<String, L>>, Fail>;
            fn boxed(&self, #[default(json = $hi)] v: Box<L>) -> Result<Box<L>, Fail>;
            fn whole(&self, #[default(json = $hi_whole)] v: Holder) -> Result<Holder, Fail>;
            /// Fails with the declared error `which`, its details decoded
            /// from `details`.
            fn fail(&self, which: String, details: String) -> Result<(), Fail>;
        }
    };
}

/// One wagon per leaf type. A leaf in a list (`Vec<L>`) takes the pieces in
/// `with_lists`; `u8` does not, since a `Vec<u8>` is bytes, not a list (its
/// row is `vec_u8` below), so its wagon is built without them.
macro_rules! leaf_wagon {
    ($m:ident, $name:literal, $iface:tt, $file:tt, $leaf:ty,
     lo = $lo:literal, hi = [$hi:tt, $hi_list:tt, $hi_map:tt, $hi_deep:tt, $hi_whole:tt],
     bad = [$($bad:literal),*]) => {
        leaf_wagon!(@build true, $m, $name, $iface, $file, $leaf,
            lo = $lo, hi = [$hi, $hi_list, $hi_map, $hi_deep, $hi_whole], bad = [$($bad),*],
            field = { pub d: Vec<L>, },
            variant = { List { message: String, details: Vec<L> }, },
            impls = {
                fn list(&self, v: Vec<L>) -> Result<Vec<L>, Fail> { Ok(v) }
                fn opt_list(&self, v: Option<Vec<L>>) -> Result<Option<Vec<L>>, Fail> { Ok(v) }
            },
            pieces = {
                fn list_error(which: &str, text: &str) -> Fail {
                    match which {
                        "list" => Fail::List { message: String::from("m"), details: details(text) },
                        other => panic!("no declared error {other}"),
                    }
                }
                fn list_typed(c: &MatrixHttpClient, shape: &str, v: Option<Value>) -> Result<Value, String> {
                    let e = |e: Fail| e.to_string();
                    Ok(match (shape, v) {
                        ("list", None) => written(&c.list_call().send().map_err(e)?),
                        ("list", Some(v)) => written(&c.list_call().v(arg(&v)).send().map_err(e)?),
                        ("opt_list", None) => written(&c.opt_list_call().send().map_err(e)?),
                        ("opt_list", Some(v)) => written(&c.opt_list_call().v(arg(&v)).send().map_err(e)?),
                        (other, _) => panic!("no position {other}"),
                    })
                }
                fn list_details(shape: &str, error: Fail) -> Result<Value, String> {
                    match error {
                        Fail::List { details, .. } if shape == "list" => Ok(written(&details)),
                        other => Err(format!("not the declared variant: {other:?}")),
                    }
                }
            });
    };
    ($m:ident, $name:literal, $iface:tt, $file:tt, $leaf:ty, without_lists,
     lo = $lo:literal, hi = [$hi:tt, $hi_map:tt, $hi_deep:tt, $hi_whole:tt],
     bad = [$($bad:literal),*]) => {
        leaf_wagon!(@build false, $m, $name, $iface, $file, $leaf,
            lo = $lo, hi = [$hi, "", $hi_map, $hi_deep, $hi_whole], bad = [$($bad),*],
            field = {},
            variant = {},
            impls = {},
            pieces = {
                fn list_error(which: &str, _: &str) -> Fail {
                    panic!("no declared error {which}")
                }
                fn list_typed(_: &MatrixHttpClient, shape: &str, _: Option<Value>) -> Result<Value, String> {
                    panic!("no position {shape}")
                }
                fn list_details(_: &str, error: Fail) -> Result<Value, String> {
                    Err(format!("not the declared variant: {error:?}"))
                }
            });
    };
    (@build $lists:tt, $m:ident, $name:literal, $iface:tt, $file:tt, $leaf:ty,
     lo = $lo:literal, hi = [$hi:tt, $hi_list:tt, $hi_map:tt, $hi_deep:tt, $hi_whole:tt],
     bad = [$($bad:literal),*],
     field = { $($field:tt)* }, variant = { $($variant:tt)* },
     impls = { $($impls:tt)* }, pieces = { $($pieces:tt)* }) => {
        pub mod $m {
            use super::*;

            pub type L = $leaf;

            #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
            pub struct Inner {
                pub v: L,
            }

            #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
            pub struct Holder {
                pub a: L,
                #[serde(default, skip_serializing_if = "Option::is_none")]
                pub b: Option<L>,
                pub c: Option<L>,
                $($field)*
                pub e: BTreeMap<String, L>,
                pub f: Inner,
                pub g: Vec<Inner>,
                pub h: HashMap<String, Inner>,
                pub i: Box<L>,
            }

            #[derive(Debug, WagonError)]
            pub enum Fail {
                Plain { message: String, details: L },
                $($variant)*
                Hash { message: String, details: HashMap<String, L> },
                Tree { message: String, details: BTreeMap<String, L> },
                Deep { message: String, details: Vec<HashMap<String, L>> },
                Boxed { message: String, details: Box<L> },
                Whole { message: String, details: Holder },
                Other(RpcError),
            }

            matrix_trait!($lists, $iface, $file, [$hi, $hi_list, $hi_map, $hi_deep, $hi_whole]);

            pub struct Provider;

            fn details<T: serde::de::DeserializeOwned>(text: &str) -> T {
                from_wire_str(text).expect("details the wire carries")
            }

            impl Matrix for Provider {
                fn plain(&self, v: L) -> Result<L, Fail> { Ok(v) }
                fn opt(&self, v: Option<L>) -> Result<Option<L>, Fail> { Ok(v) }
                $($impls)*
                fn hash(&self, v: HashMap<String, L>) -> Result<HashMap<String, L>, Fail> { Ok(v) }
                fn tree(&self, v: BTreeMap<String, L>) -> Result<BTreeMap<String, L>, Fail> { Ok(v) }
                fn deep(&self, v: Vec<HashMap<String, L>>) -> Result<Vec<HashMap<String, L>>, Fail> { Ok(v) }
                fn boxed(&self, v: Box<L>) -> Result<Box<L>, Fail> { Ok(v) }
                fn whole(&self, v: Holder) -> Result<Holder, Fail> { Ok(v) }
                fn fail(&self, which: String, text: String) -> Result<(), Fail> {
                    let message = String::from("m");
                    Err(match which.as_str() {
                        "plain" => Fail::Plain { message, details: details(&text) },
                        "hash" => Fail::Hash { message, details: details(&text) },
                        "tree" => Fail::Tree { message, details: details(&text) },
                        "deep" => Fail::Deep { message, details: details(&text) },
                        "boxed" => Fail::Boxed { message, details: details(&text) },
                        "whole" => Fail::Whole { message, details: details(&text) },
                        other => list_error(other, &text),
                    })
                }
            }

            $($pieces)*

            fn arg<T: serde::de::DeserializeOwned>(v: &Value) -> T {
                from_wire_str(&v.to_string()).expect("a value of the type")
            }

            /// A call through the generated caller: with `v`, the value
            /// given (decoded from its JSON) is sent; without, the argument
            /// is left out. The result, as JSON.
            fn typed(c: &MatrixHttpClient, shape: &str, v: Option<Value>) -> Result<Value, String> {
                let e = |e: Fail| e.to_string();
                Ok(match (shape, v) {
                    ("plain", None) => written(&c.plain_call().send().map_err(e)?),
                    ("plain", Some(v)) => written(&c.plain_call().v(arg(&v)).send().map_err(e)?),
                    ("opt", None) => written(&c.opt_call().send().map_err(e)?),
                    ("opt", Some(v)) => written(&c.opt_call().v(arg(&v)).send().map_err(e)?),
                    ("hash", None) => written(&c.hash_call().send().map_err(e)?),
                    ("hash", Some(v)) => written(&c.hash_call().v(arg(&v)).send().map_err(e)?),
                    ("tree", None) => written(&c.tree_call().send().map_err(e)?),
                    ("tree", Some(v)) => written(&c.tree_call().v(arg(&v)).send().map_err(e)?),
                    ("deep", None) => written(&c.deep_call().send().map_err(e)?),
                    ("deep", Some(v)) => written(&c.deep_call().v(arg(&v)).send().map_err(e)?),
                    ("boxed", None) => written(&c.boxed_call().send().map_err(e)?),
                    ("boxed", Some(v)) => written(&c.boxed_call().v(arg(&v)).send().map_err(e)?),
                    ("whole", None) => written(&c.whole_call().send().map_err(e)?),
                    ("whole", Some(v)) => written(&c.whole_call().v(arg(&v)).send().map_err(e)?),
                    (other, v) => return list_typed(c, other, v),
                })
            }

            /// The details the generated caller decodes from a declared
            /// error, as JSON; an error that is not the declared variant is
            /// a failure.
            fn typed_details(c: &MatrixHttpClient, shape: &str, v: &Value) -> Result<Value, String> {
                match c.fail_call(shape.to_string(), v.to_string()).send() {
                    Ok(()) => Err("no error".to_string()),
                    Err(Fail::Plain { details, .. }) if shape == "plain" => Ok(written(&details)),
                    Err(Fail::Hash { details, .. }) if shape == "hash" => Ok(written(&details)),
                    Err(Fail::Tree { details, .. }) if shape == "tree" => Ok(written(&details)),
                    Err(Fail::Deep { details, .. }) if shape == "deep" => Ok(written(&details)),
                    Err(Fail::Boxed { details, .. }) if shape == "boxed" => Ok(written(&details)),
                    Err(Fail::Whole { details, .. }) if shape == "whole" => Ok(written(&details)),
                    Err(other) => list_details(shape, other),
                }
            }

            pub fn mount(m: Mount) -> Mount {
                provide::<dyn Matrix>(Arc::new(Provider));
                m.interface::<dyn Matrix>()
            }

            pub fn cells(base: &str, tally: &mut Tally) {
                let (_, description) = committed($file);
                let lo: Value = serde_json::from_str($lo).expect("lo");
                let hi: Value = serde_json::from_str($hi).expect("hi");
                let bad: Vec<Value> = vec![$(serde_json::from_str($bad).expect("bad")),*];
                let peer = Peer::start();
                let client = client_with::<MatrixHttpClient>(ClientOptions::new().url(&peer.url))
                    .expect("the client");
                let lists: bool = $lists;
                let mut shapes: Vec<&str> = SIGNATURE
                    .iter()
                    .copied()
                    .filter(|s| lists || !matches!(*s, "list" | "opt_list"))
                    .collect();
                shapes.push("whole");
                signature_cells(
                    base,
                    $iface,
                    &peer,
                    &description,
                    &shapes,
                    lists,
                    &lo,
                    &hi,
                    &bad,
                    &|shape, v| typed(&client, shape, v),
                    tally,
                );
                details_cells(
                    base,
                    $iface,
                    &peer,
                    lists,
                    &lo,
                    &|shape, v| typed_details(&client, shape, v),
                    tally,
                );
                exports_as_committed::<dyn Matrix>($file);
                tally.leaves.push($name);
            }
        }
    };
}

/// A `Vec<u8>` is bytes in a parameter or a result, in every position a
/// signature can put it except `Box`; it declares no errors, since details
/// are written by Serde (the refused places are compile-fail cases).
pub mod vec_u8 {
    use super::*;

    pub type L = Vec<u8>;

    // Written out: the codec sees a `Vec<u8>` only as the signature spells
    // it, and refuses one behind the alias `L`.
    #[wagon(name = "MatrixVecU8", description = "matrix/vec-u8.interface.json")]
    pub trait Matrix: Send + Sync {
        fn plain(&self, #[default(json = r#""SGk=""#)] v: Vec<u8>) -> Result<Vec<u8>, RpcError>;
        fn opt(
            &self,
            #[default(json = r#""SGk=""#)] v: Option<Vec<u8>>,
        ) -> Result<Option<Vec<u8>>, RpcError>;
        fn list(
            &self,
            #[default(json = r#"["SGk="]"#)] v: Vec<Vec<u8>>,
        ) -> Result<Vec<Vec<u8>>, RpcError>;
        fn opt_list(
            &self,
            #[default(json = r#"["SGk="]"#)] v: Option<Vec<Vec<u8>>>,
        ) -> Result<Option<Vec<Vec<u8>>>, RpcError>;
        fn hash(
            &self,
            #[default(json = r#"{"k":"SGk="}"#)] v: HashMap<String, Vec<u8>>,
        ) -> Result<HashMap<String, Vec<u8>>, RpcError>;
        fn tree(
            &self,
            #[default(json = r#"{"k":"SGk="}"#)] v: BTreeMap<String, Vec<u8>>,
        ) -> Result<BTreeMap<String, Vec<u8>>, RpcError>;
        fn deep(
            &self,
            #[default(json = r#"[{"k":"SGk="}]"#)] v: Vec<HashMap<String, Vec<u8>>>,
        ) -> Result<Vec<HashMap<String, Vec<u8>>>, RpcError>;
    }

    pub struct Provider;

    impl Matrix for Provider {
        fn plain(&self, v: L) -> Result<L, RpcError> { Ok(v) }
        fn opt(&self, v: Option<L>) -> Result<Option<L>, RpcError> { Ok(v) }
        fn list(&self, v: Vec<L>) -> Result<Vec<L>, RpcError> { Ok(v) }
        fn opt_list(&self, v: Option<Vec<L>>) -> Result<Option<Vec<L>>, RpcError> { Ok(v) }
        fn hash(&self, v: HashMap<String, L>) -> Result<HashMap<String, L>, RpcError> { Ok(v) }
        fn tree(&self, v: BTreeMap<String, L>) -> Result<BTreeMap<String, L>, RpcError> { Ok(v) }
        fn deep(&self, v: Vec<HashMap<String, L>>) -> Result<Vec<HashMap<String, L>>, RpcError> { Ok(v) }
    }

    /// The SDK's bytes in place of each `Vec<u8>`, for the JSON of a value.
    fn bytes(v: &Value) -> Vec<u8> {
        caravan_rpc::codec::decode_base64_strict(v.as_str().expect("base64")).expect("base64")
    }

    fn typed(c: &MatrixHttpClient, shape: &str, v: Option<Value>) -> Result<Value, String> {
        let e = |e: RpcError| e.to_string();
        // The values go through `Bytes` only to be written as JSON here.
        let b = |v: &[u8]| Bytes(v.to_vec());
        let map = |v: &Value| -> HashMap<String, L> {
            v.as_object().expect("a map").iter().map(|(k, x)| (k.clone(), bytes(x))).collect()
        };
        Ok(match (shape, v) {
            ("plain", None) => written(&b(&c.plain_call().send().map_err(e)?)),
            ("plain", Some(v)) => written(&b(&c.plain_call().v(bytes(&v)).send().map_err(e)?)),
            ("opt", None) => written(&c.opt_call().send().map_err(e)?.map(|x| b(&x))),
            ("opt", Some(v)) => written(&c.opt_call().v(Some(bytes(&v))).send().map_err(e)?.map(|x| b(&x))),
            ("list", None) => written(&c.list_call().send().map_err(e)?.iter().map(|x| b(x)).collect::<Vec<_>>()),
            ("list", Some(v)) => {
                let arg: Vec<L> = v.as_array().expect("a list").iter().map(bytes).collect();
                written(&c.list_call().v(arg).send().map_err(e)?.iter().map(|x| b(x)).collect::<Vec<_>>())
            }
            ("opt_list", None) => written(
                &c.opt_list_call().send().map_err(e)?.map(|l| l.iter().map(|x| b(x)).collect::<Vec<_>>()),
            ),
            ("opt_list", Some(v)) => {
                let arg: Vec<L> = v.as_array().expect("a list").iter().map(bytes).collect();
                written(
                    &c.opt_list_call()
                        .v(Some(arg))
                        .send()
                        .map_err(e)?
                        .map(|l| l.iter().map(|x| b(x)).collect::<Vec<_>>()),
                )
            }
            ("hash", None) => written(
                &c.hash_call().send().map_err(e)?.iter().map(|(k, x)| (k.clone(), b(x))).collect::<HashMap<_, _>>(),
            ),
            ("hash", Some(v)) => written(
                &c.hash_call()
                    .v(map(&v))
                    .send()
                    .map_err(e)?
                    .iter()
                    .map(|(k, x)| (k.clone(), b(x)))
                    .collect::<HashMap<_, _>>(),
            ),
            ("tree", None) => written(
                &c.tree_call().send().map_err(e)?.iter().map(|(k, x)| (k.clone(), b(x))).collect::<BTreeMap<_, _>>(),
            ),
            ("tree", Some(v)) => written(
                &c.tree_call()
                    .v(map(&v).into_iter().collect())
                    .send()
                    .map_err(e)?
                    .iter()
                    .map(|(k, x)| (k.clone(), b(x)))
                    .collect::<BTreeMap<_, _>>(),
            ),
            ("deep", None) => written(
                &c.deep_call()
                    .send()
                    .map_err(e)?
                    .iter()
                    .map(|m| m.iter().map(|(k, x)| (k.clone(), b(x))).collect::<HashMap<_, _>>())
                    .collect::<Vec<_>>(),
            ),
            ("deep", Some(v)) => {
                let arg: Vec<HashMap<String, L>> = v.as_array().expect("a list").iter().map(map).collect();
                written(
                    &c.deep_call()
                        .v(arg)
                        .send()
                        .map_err(e)?
                        .iter()
                        .map(|m| m.iter().map(|(k, x)| (k.clone(), b(x))).collect::<HashMap<_, _>>())
                        .collect::<Vec<_>>(),
                )
            }
            (other, _) => panic!("no position {other}"),
        })
    }

    pub fn mount(m: Mount) -> Mount {
        provide::<dyn Matrix>(Arc::new(Provider));
        m.interface::<dyn Matrix>()
    }

    pub fn cells(base: &str, tally: &mut Tally) {
        let file = "matrix/vec-u8.interface.json";
        let (_, description) = committed(file);
        let lo = json!("AAEC/w==");
        let hi = json!("SGk=");
        let peer = Peer::start();
        let client =
            client_with::<MatrixHttpClient>(ClientOptions::new().url(&peer.url)).expect("the client");
        signature_cells(
            base,
            "MatrixVecU8",
            &peer,
            &description,
            &SIGNATURE[..7],
            true,
            &lo,
            &hi,
            &[],
            &|shape, v| typed(&client, shape, v),
            tally,
        );
        exports_as_committed::<dyn Matrix>(file);
        tally.leaves.push("Vec<u8>");
    }
}

leaf_wagon!(bool_leaf, "bool", "MatrixBool", "matrix/bool.interface.json", bool,
    lo = "false",
    hi = ["true", "[true]", r#"{"k":true}"#, r#"[{"k":true}]"#,
        r#"{"a":true,"b":true,"c":true,"d":[true],"e":{"k":true},"f":{"v":true},"g":[{"v":true}],"h":{"k":{"v":true}},"i":true}"#],
    bad = []);
leaf_wagon!(i8_leaf, "i8", "MatrixI8", "matrix/i8.interface.json", i8,
    lo = "-128",
    hi = ["127", "[127]", r#"{"k":127}"#, r#"[{"k":127}]"#,
        r#"{"a":127,"b":127,"c":127,"d":[127],"e":{"k":127},"f":{"v":127},"g":[{"v":127}],"h":{"k":{"v":127}},"i":127}"#],
    bad = ["128", "-129"]);
leaf_wagon!(i16_leaf, "i16", "MatrixI16", "matrix/i16.interface.json", i16,
    lo = "-32768",
    hi = ["32767", "[32767]", r#"{"k":32767}"#, r#"[{"k":32767}]"#,
        r#"{"a":32767,"b":32767,"c":32767,"d":[32767],"e":{"k":32767},"f":{"v":32767},"g":[{"v":32767}],"h":{"k":{"v":32767}},"i":32767}"#],
    bad = ["32768", "-32769"]);
leaf_wagon!(i32_leaf, "i32", "MatrixI32", "matrix/i32.interface.json", i32,
    lo = "-2147483648",
    hi = ["2147483647", "[2147483647]", r#"{"k":2147483647}"#, r#"[{"k":2147483647}]"#,
        r#"{"a":2147483647,"b":2147483647,"c":2147483647,"d":[2147483647],"e":{"k":2147483647},"f":{"v":2147483647},"g":[{"v":2147483647}],"h":{"k":{"v":2147483647}},"i":2147483647}"#],
    bad = ["2147483648", "-2147483649"]);
leaf_wagon!(i64_leaf, "i64", "MatrixI64", "matrix/i64.interface.json", i64,
    lo = "-9007199254740991",
    hi = ["9007199254740991", "[9007199254740991]", r#"{"k":9007199254740991}"#, r#"[{"k":9007199254740991}]"#,
        r#"{"a":9007199254740991,"b":9007199254740991,"c":9007199254740991,"d":[9007199254740991],"e":{"k":9007199254740991},"f":{"v":9007199254740991},"g":[{"v":9007199254740991}],"h":{"k":{"v":9007199254740991}},"i":9007199254740991}"#],
    bad = []);
leaf_wagon!(isize_leaf, "isize", "MatrixIsize", "matrix/isize.interface.json", isize,
    lo = "-9007199254740991",
    hi = ["9007199254740991", "[9007199254740991]", r#"{"k":9007199254740991}"#, r#"[{"k":9007199254740991}]"#,
        r#"{"a":9007199254740991,"b":9007199254740991,"c":9007199254740991,"d":[9007199254740991],"e":{"k":9007199254740991},"f":{"v":9007199254740991},"g":[{"v":9007199254740991}],"h":{"k":{"v":9007199254740991}},"i":9007199254740991}"#],
    bad = []);
leaf_wagon!(u8_leaf, "u8", "MatrixU8", "matrix/u8.interface.json", u8, without_lists,
    lo = "0",
    hi = ["255", r#"{"k":255}"#, r#"[{"k":255}]"#,
        r#"{"a":255,"b":255,"c":255,"e":{"k":255},"f":{"v":255},"g":[{"v":255}],"h":{"k":{"v":255}},"i":255}"#],
    bad = ["256", "-1"]);
leaf_wagon!(u16_leaf, "u16", "MatrixU16", "matrix/u16.interface.json", u16,
    lo = "0",
    hi = ["65535", "[65535]", r#"{"k":65535}"#, r#"[{"k":65535}]"#,
        r#"{"a":65535,"b":65535,"c":65535,"d":[65535],"e":{"k":65535},"f":{"v":65535},"g":[{"v":65535}],"h":{"k":{"v":65535}},"i":65535}"#],
    bad = ["65536", "-1"]);
leaf_wagon!(u32_leaf, "u32", "MatrixU32", "matrix/u32.interface.json", u32,
    lo = "0",
    hi = ["4294967295", "[4294967295]", r#"{"k":4294967295}"#, r#"[{"k":4294967295}]"#,
        r#"{"a":4294967295,"b":4294967295,"c":4294967295,"d":[4294967295],"e":{"k":4294967295},"f":{"v":4294967295},"g":[{"v":4294967295}],"h":{"k":{"v":4294967295}},"i":4294967295}"#],
    bad = ["4294967296", "-1"]);
leaf_wagon!(u64_leaf, "u64", "MatrixU64", "matrix/u64.interface.json", u64,
    lo = "0",
    hi = ["9007199254740991", "[9007199254740991]", r#"{"k":9007199254740991}"#, r#"[{"k":9007199254740991}]"#,
        r#"{"a":9007199254740991,"b":9007199254740991,"c":9007199254740991,"d":[9007199254740991],"e":{"k":9007199254740991},"f":{"v":9007199254740991},"g":[{"v":9007199254740991}],"h":{"k":{"v":9007199254740991}},"i":9007199254740991}"#],
    bad = ["-1"]);
leaf_wagon!(usize_leaf, "usize", "MatrixUsize", "matrix/usize.interface.json", usize,
    lo = "0",
    hi = ["9007199254740991", "[9007199254740991]", r#"{"k":9007199254740991}"#, r#"[{"k":9007199254740991}]"#,
        r#"{"a":9007199254740991,"b":9007199254740991,"c":9007199254740991,"d":[9007199254740991],"e":{"k":9007199254740991},"f":{"v":9007199254740991},"g":[{"v":9007199254740991}],"h":{"k":{"v":9007199254740991}},"i":9007199254740991}"#],
    bad = ["-1"]);
leaf_wagon!(f32_leaf, "f32", "MatrixF32", "matrix/f32.interface.json", f32,
    lo = "0.5",
    hi = ["-1.5", "[-1.5]", r#"{"k":-1.5}"#, r#"[{"k":-1.5}]"#,
        r#"{"a":-1.5,"b":-1.5,"c":-1.5,"d":[-1.5],"e":{"k":-1.5},"f":{"v":-1.5},"g":[{"v":-1.5}],"h":{"k":{"v":-1.5}},"i":-1.5}"#],
    bad = ["1e+40", "-1e+40"]);
leaf_wagon!(f64_leaf, "f64", "MatrixF64", "matrix/f64.interface.json", f64,
    lo = "0.1",
    hi = ["-1e+300", "[-1e+300]", r#"{"k":-1e+300}"#, r#"[{"k":-1e+300}]"#,
        r#"{"a":-1e+300,"b":-1e+300,"c":-1e+300,"d":[-1e+300],"e":{"k":-1e+300},"f":{"v":-1e+300},"g":[{"v":-1e+300}],"h":{"k":{"v":-1e+300}},"i":-1e+300}"#],
    bad = []);
leaf_wagon!(string_leaf, "String", "MatrixString", "matrix/string.interface.json", String,
    lo = r#""é \"\\ \u0001""#,
    hi = [r#""hi""#, r#"["hi"]"#, r#"{"k":"hi"}"#, r#"[{"k":"hi"}]"#,
        r#"{"a":"hi","b":"hi","c":"hi","d":["hi"],"e":{"k":"hi"},"f":{"v":"hi"},"g":[{"v":"hi"}],"h":{"k":{"v":"hi"}},"i":"hi"}"#],
    bad = []);
leaf_wagon!(bytes_leaf, "Bytes", "MatrixBytes", "matrix/bytes.interface.json", Bytes,
    lo = r#""AAEC/w==""#,
    hi = [r#""SGk=""#, r#"["SGk="]"#, r#"{"k":"SGk="}"#, r#"[{"k":"SGk="}]"#,
        r#"{"a":"SGk=","b":"SGk=","c":"SGk=","d":["SGk="],"e":{"k":"SGk="},"f":{"v":"SGk="},"g":[{"v":"SGk="}],"h":{"k":{"v":"SGk="}},"i":"SGk="}"#],
    bad = []);
leaf_wagon!(enum_leaf, "enum", "MatrixEnum", "matrix/enum.interface.json", Shade,
    lo = r#""light""#,
    hi = [r#""dark_gray""#, r#"["dark_gray"]"#, r#"{"k":"dark_gray"}"#, r#"[{"k":"dark_gray"}]"#,
        r#"{"a":"dark_gray","b":"dark_gray","c":"dark_gray","d":["dark_gray"],"e":{"k":"dark_gray"},"f":{"v":"dark_gray"},"g":[{"v":"dark_gray"}],"h":{"k":{"v":"dark_gray"}},"i":"dark_gray"}"#],
    bad = []);
leaf_wagon!(struct_leaf, "struct", "MatrixStruct", "matrix/struct.interface.json", Leaf,
    lo = r#"{"n":-1}"#,
    hi = [r#"{"n":7,"note":"x"}"#, r#"[{"n":7,"note":"x"}]"#, r#"{"k":{"n":7,"note":"x"}}"#, r#"[{"k":{"n":7,"note":"x"}}]"#,
        r#"{"a":{"n":7,"note":"x"},"b":{"n":7,"note":"x"},"c":{"n":7,"note":"x"},"d":[{"n":7,"note":"x"}],"e":{"k":{"n":7,"note":"x"}},"f":{"v":{"n":7,"note":"x"}},"g":[{"v":{"n":7,"note":"x"}}],"h":{"k":{"v":{"n":7,"note":"x"}}},"i":{"n":7,"note":"x"}}"#],
    bad = []);

/// The leaf wagons, by the leaf type's name as `src/interface/shape.rs`
/// writes it.
type Run = fn(&str, &mut Tally);
const LEAVES: [(&str, fn(Mount) -> Mount, Run); 18] = [
    ("bool", bool_leaf::mount, bool_leaf::cells),
    ("i8", i8_leaf::mount, i8_leaf::cells),
    ("i16", i16_leaf::mount, i16_leaf::cells),
    ("i32", i32_leaf::mount, i32_leaf::cells),
    ("i64", i64_leaf::mount, i64_leaf::cells),
    ("isize", isize_leaf::mount, isize_leaf::cells),
    ("u8", u8_leaf::mount, u8_leaf::cells),
    ("u16", u16_leaf::mount, u16_leaf::cells),
    ("u32", u32_leaf::mount, u32_leaf::cells),
    ("u64", u64_leaf::mount, u64_leaf::cells),
    ("usize", usize_leaf::mount, usize_leaf::cells),
    ("f32", f32_leaf::mount, f32_leaf::cells),
    ("f64", f64_leaf::mount, f64_leaf::cells),
    ("String", string_leaf::mount, string_leaf::cells),
    ("Bytes", bytes_leaf::mount, bytes_leaf::cells),
    ("enum", enum_leaf::mount, enum_leaf::cells),
    ("struct", struct_leaf::mount, struct_leaf::cells),
    ("Vec<u8>", vec_u8::mount, vec_u8::cells),
];

/// Every wagon, served on a loopback port.
fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        // SAFETY: called before any other thread of this process starts.
        unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
        let mut mount = Mount::new();
        for (_, add, _) in LEAVES {
            mount = add(mount);
        }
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
    })
}

/// The leaf types `src/interface/shape.rs` gives a wire shape (`leaf!`,
/// `integer!` and `impl WireType for <name>`), and the containers
/// (`impl<…> WireType for <name><…>`).
fn shape_rs() -> (BTreeSet<String>, BTreeSet<String>) {
    let text = std::fs::read_to_string(
        Path::new(env!("CARGO_MANIFEST_DIR")).join("src/interface/shape.rs"),
    )
    .expect("shape.rs");
    let mut leaves = BTreeSet::new();
    let mut containers = BTreeSet::new();
    let last = |name: &str| name.rsplit("::").next().unwrap_or(name).trim().to_string();
    for line in text.lines() {
        let line = line.trim();
        if let Some(rest) = line.strip_prefix("leaf!(") {
            let list = rest.split_once(':').map_or(rest, |(_, l)| l);
            for name in list.trim_end_matches(");").split(',') {
                leaves.insert(last(name));
            }
        } else if let Some(rest) = line.strip_prefix("integer!(") {
            for name in rest.trim_end_matches(");").split(',') {
                leaves.insert(last(name));
            }
        } else if let Some(rest) = line.strip_prefix("impl WireType for ") {
            // `$ty` is the macros' own.
            if !rest.starts_with('$') {
                leaves.insert(last(rest.trim_end_matches(" {")));
            }
        } else if line.starts_with("impl<") && line.contains("> WireType for ") {
            let (_, rest) = line.split_once("> WireType for ").expect("a container");
            let name = rest.split('<').next().expect("a name");
            containers.insert(last(name));
        }
    }
    // The type a struct's lookup gives for a field it does not have.
    leaves.remove("Absent");
    (leaves, containers)
}

#[test]
fn the_matrix_covers_every_leaf_type_and_container() {
    let (leaves, containers) = shape_rs();
    let covered: BTreeSet<String> = LEAVES
        .iter()
        .map(|(n, _, _)| n.to_string())
        .filter(|n| !matches!(n.as_str(), "enum" | "struct" | "Vec<u8>"))
        .collect();
    assert_eq!(covered, leaves, "the leaf types in the matrix and in shape.rs");
    let want: BTreeSet<String> = ["Box", "BTreeMap", "HashMap", "Option", "Vec"]
        .map(String::from)
        .into();
    assert_eq!(containers, want, "the containers in shape.rs; add a position for a new one");
}

#[test]
fn every_leaf_in_every_position_is_carried_as_described() {
    let base = base();
    let mut tally = Tally::default();
    for (name, _, cells) in LEAVES {
        cells(base, &mut tally);
        assert_eq!(tally.leaves.last().copied(), Some(name), "{name} ran to the end");
    }
    // 16 leaf types with every position: the 8 signature positions and the 9
    // struct fields, sent, left out and as a result (3 × 17), and as details
    // (6 signature positions and the 9 fields). `u8` in every position but
    // the 4 that hold it in a list (`Vec<u8>` is bytes): 2 signature
    // positions and 1 field three ways, and 1 details position and 1 field.
    // `Vec<u8>` in the 7 signature positions where it is bytes, three ways.
    let full = 3 * (SIGNATURE.len() + FIELDS.len()) + DETAILS.len() + FIELDS.len();
    assert_eq!(full, 66);
    let u8_row = full - 3 * 3 - 2;
    let vec_u8 = 3 * 7;
    assert_eq!(tally.leaves.len(), LEAVES.len());
    assert_eq!(tally.cells(), 16 * full + u8_row + vec_u8, "{tally:?}");
    assert_eq!(tally.cells(), 1132);
    // The values the description allows and the Rust type cannot hold, in
    // every signature position and field: 2 for each of i8, i16, i32, u16,
    // u32 and f32, 1 for each of u64 and usize, and 2 for u8 outside lists.
    let all = SIGNATURE.len() + FIELDS.len();
    assert_eq!(tally.refused, (6 * 2 + 2) * all + 2 * (all - 3), "{tally:?}");
}
