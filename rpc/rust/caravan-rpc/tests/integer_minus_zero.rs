//! The integer token `-0` (`wire/wire-v2.md`, the type table: an integer
//! token has no fraction or exponent). `-0` is the integer 0 in every integer
//! position of every integer width; `-0.0`, `-0e0` and `0.0` are not integer
//! tokens and are refused, and `-1` is refused for an unsigned type. The table
//! runs through a described wagon and a bare one, on the provider's side
//! (arguments: the value itself, inside an `Option`, a list and a map, and a
//! struct's field) and on the caller's (a result, a struct's field in a
//! result, a declared error's details).

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::collections::BTreeMap;
use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::{Arc, OnceLock};

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};
use serde_json::Value;

/// One field of each integer type, `n_` and the type's name.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Fields {
    pub n_i8: i8,
    pub n_i16: i16,
    pub n_i32: i32,
    pub n_i64: i64,
    pub n_isize: isize,
    pub n_u8: u8,
    pub n_u16: u16,
    pub n_u32: u32,
    pub n_u64: u64,
    pub n_usize: usize,
}

#[derive(Debug, WagonError)]
pub enum ZeroError {
    TooMany { message: String, details: u64 },
    Other(RpcError),
}

/// The trait, once with a description and once without: for each integer
/// type, a method that takes it in four positions and returns what it
/// decoded, and one that returns it.
macro_rules! zeros {
    ($(#[$attr:meta])* $name:ident: $(($take:ident, $give:ident, $t:ty)),*) => {
        $(#[$attr])*
        pub trait $name: Send + Sync {
            $(
                fn $take(
                    &self,
                    v: $t,
                    o: Option<$t>,
                    l: Vec<Option<$t>>,
                    m: BTreeMap<String, $t>,
                ) -> Result<Vec<i64>, RpcError>;
                fn $give(&self) -> Result<$t, RpcError>;
            )*
            fn fields(&self, f: Fields) -> Result<Vec<i64>, RpcError>;
            fn give_fields(&self) -> Result<Fields, RpcError>;
            fn fail(&self) -> Result<(), ZeroError>;
        }

        impl $name for Provider {
            $(
                fn $take(
                    &self,
                    v: $t,
                    o: Option<$t>,
                    l: Vec<Option<$t>>,
                    m: BTreeMap<String, $t>,
                ) -> Result<Vec<i64>, RpcError> {
                    let o = o.map_or(99, |x| x as i64);
                    let l = l.first().copied().flatten().map_or(99, |x| x as i64);
                    let m = m.get("k").map_or(99, |x| *x as i64);
                    Ok(vec![v as i64, o, l, m])
                }
                fn $give(&self) -> Result<$t, RpcError> {
                    Ok(0)
                }
            )*
            fn fields(&self, f: Fields) -> Result<Vec<i64>, RpcError> {
                Ok(vec![
                    f.n_i8 as i64, f.n_i16 as i64, f.n_i32 as i64, f.n_i64, f.n_isize as i64,
                    f.n_u8 as i64, f.n_u16 as i64, f.n_u32 as i64, f.n_u64 as i64, f.n_usize as i64,
                ])
            }
            fn give_fields(&self) -> Result<Fields, RpcError> {
                Ok(Fields {
                    n_i8: 0, n_i16: 0, n_i32: 0, n_i64: 0, n_isize: 0,
                    n_u8: 0, n_u16: 0, n_u32: 0, n_u64: 0, n_usize: 0,
                })
            }
            fn fail(&self) -> Result<(), ZeroError> {
                Ok(())
            }
        }
    };
}

pub struct Provider;

zeros!(
    #[wagon(description = "trybuild/descriptions/minus-zero.interface.json")]
    Zeros:
    (take_i8, give_i8, i8), (take_i16, give_i16, i16), (take_i32, give_i32, i32),
    (take_i64, give_i64, i64), (take_isize, give_isize, isize), (take_u8, give_u8, u8),
    (take_u16, give_u16, u16), (take_u32, give_u32, u32), (take_u64, give_u64, u64),
    (take_usize, give_usize, usize)
);

zeros!(
    #[wagon]
    BareZeros:
    (take_i8, give_i8, i8), (take_i16, give_i16, i16), (take_i32, give_i32, i32),
    (take_i64, give_i64, i64), (take_isize, give_isize, isize), (take_u8, give_u8, u8),
    (take_u16, give_u16, u16), (take_u32, give_u32, u32), (take_u64, give_u64, u64),
    (take_usize, give_usize, usize)
);

/// The integer types, by their Rust names, and whether each is signed.
const TYPES: [(&str, bool); 10] = [
    ("i8", true),
    ("i16", true),
    ("i32", true),
    ("i64", true),
    ("isize", true),
    ("u8", false),
    ("u16", false),
    ("u32", false),
    ("u64", false),
    ("usize", false),
];

/// The tokens, and the integer each one is, if it is one.
const TOKENS: [(&str, Option<i64>); 6] = [
    ("-0", Some(0)),
    ("0", Some(0)),
    ("-0.0", None),
    ("-0e0", None),
    ("0.0", None),
    ("-1", Some(-1)),
];

/// What `token` decodes to in an integer of a type signed or not: the
/// integer, or `None` for a refusal.
fn expected(token: &str, signed: bool) -> Option<i64> {
    let (_, value) = TOKENS.iter().find(|(t, _)| *t == token).expect("a token");
    value.filter(|v| signed || *v >= 0)
}

/// Both wagons, and how a call names each.
const WAGONS: [(&str, &str); 2] = [("Zeros", "Zeros@1.0.0"), ("BareZeros", "BareZeros")];

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        // SAFETY: called before any other thread of this process starts.
        unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
        provide::<dyn Zeros>(Arc::new(Provider));
        provide::<dyn BareZeros>(Arc::new(Provider));
        let mounted = Mount::new()
            .interface::<dyn Zeros>()
            .interface::<dyn BareZeros>()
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

/// A raw call with the request body `args` as text: the status and the body.
fn call(wagon: (&str, &str), method: &str, args: &str) -> (u16, Value) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/{}/{method}", base(), wagon.0))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", wagon.1)
        .body(format!("{{\"args\":{args}}}"))
        .send()
        .expect("a call");
    let status = response.status().as_u16();
    (status, support::answer(status, &response.bytes().expect("a body")))
}

/// Check one call: `want` is the list the provider returns, or `None` for
/// `400 bad-argument`.
fn check(wagon: (&str, &str), method: &str, args: &str, want: Option<Vec<i64>>, case: &str) {
    let (status, body) = call(wagon, method, args);
    match want {
        Some(list) => assert_eq!(
            (status, &body["result"]),
            (200, &Value::from(list)),
            "{case}: {args}: {body}"
        ),
        None => assert_eq!(
            (status, &body["error"]["code"]),
            (400, &Value::from("bad-argument")),
            "{case}: {args}: {body}"
        ),
    }
}

#[test]
fn an_argument_token_minus_zero_is_the_integer_zero() {
    let mut cases = 0;
    for wagon in WAGONS {
        for (ty, signed) in TYPES {
            let method = format!("take_{ty}");
            for (token, _) in TOKENS {
                let want = expected(token, signed);
                // Each position in turn holds the token; the others hold 1.
                let positions = [
                    format!("{{\"v\":{token},\"o\":1,\"l\":[1],\"m\":{{\"k\":1}}}}"),
                    format!("{{\"v\":1,\"o\":{token},\"l\":[1],\"m\":{{\"k\":1}}}}"),
                    format!("{{\"v\":1,\"o\":1,\"l\":[{token}],\"m\":{{\"k\":1}}}}"),
                    format!("{{\"v\":1,\"o\":1,\"l\":[1],\"m\":{{\"k\":{token}}}}}"),
                ];
                for (at, args) in positions.iter().enumerate() {
                    let list = want.map(|v| {
                        let mut list = vec![1, 1, 1, 1];
                        list[at] = v;
                        list
                    });
                    check(wagon, &method, args, list, &format!("{} {ty} {token} position {at}", wagon.0));
                    cases += 1;
                }
                // A struct's field.
                let mut fields = Vec::new();
                let mut list = Vec::new();
                for (other, _) in TYPES {
                    if other == ty {
                        fields.push(format!("\"n_{other}\":{token}"));
                        list.push(want.unwrap_or(0));
                    } else {
                        fields.push(format!("\"n_{other}\":1"));
                        list.push(1);
                    }
                }
                let args = format!("{{\"f\":{{{}}}}}", fields.join(","));
                check(wagon, "fields", &args, want.map(|_| list), &format!("{} field {ty} {token}", wagon.0));
                cases += 1;
            }
        }
    }
    assert_eq!(cases, 2 * 10 * 6 * 5);
}

#[test]
fn a_number_argument_keeps_negative_zero() {
    // The fix reads `-0` as an integer only where an integer is expected:
    // the token is negative zero wherever a number is.
    assert_eq!(
        caravan_rpc::codec::from_wire_str::<f64>("-0").map(|v| (v, v.is_sign_negative())),
        Ok((0.0, true))
    );
    assert_eq!(
        caravan_rpc::codec::from_wire_str::<Vec<f64>>("[-0, -0.0, 0]")
            .map(|v| v.iter().map(|x| x.is_sign_negative()).collect::<Vec<_>>()),
        Ok(vec![true, true, false])
    );
    // In one text, `-0` is 0 at an integer and negative zero at a number,
    // and a string holding `-0` is a string.
    let mixed: (i64, f64, String, u8) =
        caravan_rpc::codec::from_wire_str("[-0, -0, \"-0\", -0]").expect("decoded");
    assert_eq!((mixed.0, mixed.1.is_sign_negative(), mixed.2.as_str(), mixed.3), (0, true, "-0", 0));
    assert!(caravan_rpc::codec::from_wire_str::<(i64, i64)>("[-0, -0.0]").is_err());
    assert!(caravan_rpc::codec::from_wire_str::<(i64, i64)>("[-0.0, -0]").is_err());
    assert!(caravan_rpc::codec::from_wire_str::<i64>("-0e0").is_err());
    assert!(caravan_rpc::codec::from_wire_str::<i64>("-0 ").is_ok());
    assert!(caravan_rpc::codec::from_wire_str::<i64>("-01").is_err());
}

/// A one-shot peer that answers `body` (JSON text) and returns.
fn peer(body: String) -> String {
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
        let response = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        );
        stream.write_all(response.as_bytes()).expect("write");
    });
    url
}

/// The result a typed caller of `ty`'s `give_` method decodes from a peer
/// answering `token`: the integer, or `None` for a decoding failure.
macro_rules! give {
    ($client:ident, $ty:expr, $url:expr, $(($name:literal, $call:ident)),*) => {
        match $ty {
            $(
                $name => {
                    let client = client_with::<$client>(ClientOptions::new().url($url)).expect("the client");
                    match client.$call().send() {
                        Ok(v) => Some(v as i64),
                        Err(RpcError::Transport(e)) => {
                            assert!(e.message.starts_with("failed to decode result:"), "{e:?}");
                            None
                        }
                        Err(other) => panic!("{other:?}"),
                    }
                }
            )*
            other => panic!("no type {other}"),
        }
    };
}

fn give(wagon: &str, ty: &str, url: &str) -> Option<i64> {
    if wagon == "Zeros" {
        give!(ZerosHttpClient, ty, url,
            ("i8", give_i8_call), ("i16", give_i16_call), ("i32", give_i32_call),
            ("i64", give_i64_call), ("isize", give_isize_call), ("u8", give_u8_call),
            ("u16", give_u16_call), ("u32", give_u32_call), ("u64", give_u64_call),
            ("usize", give_usize_call))
    } else {
        give!(BareZerosHttpClient, ty, url,
            ("i8", give_i8_call), ("i16", give_i16_call), ("i32", give_i32_call),
            ("i64", give_i64_call), ("isize", give_isize_call), ("u8", give_u8_call),
            ("u16", give_u16_call), ("u32", give_u32_call), ("u64", give_u64_call),
            ("usize", give_usize_call))
    }
}

/// The `Fields` a typed caller decodes from a peer answering `body`.
fn give_fields(wagon: &str, url: &str) -> Result<Fields, RpcError> {
    let options = ClientOptions::new().url(url);
    if wagon == "Zeros" {
        client_with::<ZerosHttpClient>(options).expect("the client").give_fields_call().send()
    } else {
        client_with::<BareZerosHttpClient>(options).expect("the client").give_fields_call().send()
    }
}

/// The details a typed caller decodes from a peer answering a declared error.
fn fail(wagon: &str, url: &str) -> Result<(), ZeroError> {
    let options = ClientOptions::new().url(url);
    if wagon == "Zeros" {
        client_with::<ZerosHttpClient>(options).expect("the client").fail_call().send()
    } else {
        client_with::<BareZerosHttpClient>(options).expect("the client").fail_call().send()
    }
}

#[test]
fn a_result_token_minus_zero_is_the_integer_zero() {
    // The settings are read once per process: set them first.
    base();
    let mut cases = 0;
    for (wagon, _) in WAGONS {
        for (ty, signed) in TYPES {
            for (token, _) in TOKENS {
                let want = expected(token, signed);
                let url = peer(format!("{{\"ok\":true,\"result\":{token}}}"));
                assert_eq!(give(wagon, ty, &url), want, "{wagon} result {ty} {token}");
                cases += 1;

                let mut fields = Vec::new();
                for (other, _) in TYPES {
                    let value = if other == ty { token } else { "1" };
                    fields.push(format!("\"n_{other}\":{value}"));
                }
                let url = peer(format!("{{\"ok\":true,\"result\":{{{}}}}}", fields.join(",")));
                match (give_fields(wagon, &url), want) {
                    (Ok(f), Some(v)) => {
                        let all = serde_json::to_value(&f).expect("a value");
                        assert_eq!(all[format!("n_{ty}")], Value::from(v), "{wagon} field {ty} {token}");
                    }
                    (Err(RpcError::Transport(e)), None) => {
                        assert!(e.message.starts_with("failed to decode result:"), "{e:?}");
                    }
                    (other, want) => panic!("{wagon} field {ty} {token}: {other:?}, want {want:?}"),
                }
                cases += 1;
            }
        }
        // A declared error's details: a `u64`.
        for (token, _) in TOKENS {
            let url = peer(format!(
                "{{\"ok\":false,\"error\":{{\"code\":\"TooMany\",\"message\":\"m\",\"details\":{token}}}}}"
            ));
            match (fail(wagon, &url), expected(token, false)) {
                (Err(ZeroError::TooMany { details, .. }), Some(v)) => {
                    assert_eq!(details as i64, v, "{wagon} details {token}")
                }
                (Err(ZeroError::Other(_)), None) => {}
                (other, want) => panic!("{wagon} details {token}: {other:?}, want {want:?}"),
            }
            cases += 1;
        }
    }
    assert_eq!(cases, 2 * (10 * 6 * 2 + 6));
}
