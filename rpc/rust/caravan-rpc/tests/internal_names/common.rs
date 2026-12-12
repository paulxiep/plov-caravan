// What the internal-names tests share, included by each: the types, the
// error, the traits' shape, the providers' bodies, the server and the checks.
// Each test binary holds one wagon named `Names` (described sync, described
// async, generated), since two wagons of one name cannot be served from one
// process.

use std::net::TcpListener;
use std::path::Path;

#[allow(unused_imports)]
use caravan_rpc::__macro_support::async_trait::async_trait;
use caravan_rpc::mount::Mount;
#[allow(unused_imports)]
use caravan_rpc::{ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Method {
    pub method: i64,
    pub args: i64,
    pub client: i64,
    pub remote: i64,
    pub value: i64,
    pub result: i64,
    pub e: i64,
    pub this: i64,
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "snake_case")]
pub enum Kind {
    Method,
    Args,
    Client,
    Remote,
    Over,
    ConstructClient,
    WireName,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Detail {
    pub method: i64,
}

#[derive(Debug, WagonError)]
pub enum Args {
    // An error and a type cannot share a name in a description.
    Remote { message: String, details: Detail },
    Client { message: String },
    Other(RpcError),
}

/// A trait of the names under test, sync or async, described (`described`)
/// or not (`bare`). The attribute is written in the arm that writes the
/// methods: `self` in a `macro_rules!` expansion is hygienic, and the
/// described wagon's generated code is spanned at its attribute.
#[allow(unused_macros)]
macro_rules! names_trait {
    (described $name:ident $($asyncness:tt)?) => {
        #[wagon(description = "../matrix/internal-names.interface.json")]
        pub trait $name: Send + Sync {
            $($asyncness)? fn method(
                &self,
                method: i64,
                args: i64,
                client: Method,
                #[default = 1] remote: i64,
                #[default(json = "\"wire_name\"")] over: Kind,
                #[default = 2] construct_client: i64,
                #[default = 3] wire_name: i64,
                #[default = 4] value: i64,
                #[default = 5] result: i64,
                #[default = 6] e: i64,
                #[default = 7] err: i64,
                #[default = 8] ok: i64,
                #[default = 9] out: i64,
                #[default = 10] inner: i64,
                #[default = 11] request: i64,
                #[default = 12] response: i64,
                #[default = 13] this: i64,
                #[default = 14] raw: i64,
                #[default = 15] map: i64,
                #[default = 16] target: i64,
                #[default = 17] send: i64,
            ) -> Result<Vec<i64>, RpcError>;
            $($asyncness)? fn args(&self, args: Kind) -> Result<Kind, Args>;
            $($asyncness)? fn client(&self) -> Result<Method, RpcError>;
            $($asyncness)? fn remote(&self, remote: i64) -> Result<i64, RpcError>;
            $($asyncness)? fn over(&self) -> Result<(), RpcError>;
            $($asyncness)? fn construct_client(&self) -> Result<(), RpcError>;
            $($asyncness)? fn wire_name(&self) -> Result<(), RpcError>;
            $($asyncness)? fn send(&self, #[default = 1] send: i64) -> Result<i64, RpcError>;
            $($asyncness)? fn value(&self, #[default = 1] value: i64) -> Result<i64, RpcError>;
        }
    };
    (bare $name:ident $($asyncness:tt)?) => {
        #[wagon]
        pub trait $name: Send + Sync {
            $($asyncness)? fn method(
                &self,
                method: i64,
                args: i64,
                client: Method,
                #[default = 1] remote: i64,
                #[default(json = "\"wire_name\"")] over: Kind,
                #[default = 2] construct_client: i64,
                #[default = 3] wire_name: i64,
                #[default = 4] value: i64,
                #[default = 5] result: i64,
                #[default = 6] e: i64,
                #[default = 7] err: i64,
                #[default = 8] ok: i64,
                #[default = 9] out: i64,
                #[default = 10] inner: i64,
                #[default = 11] request: i64,
                #[default = 12] response: i64,
                #[default = 13] this: i64,
                #[default = 14] raw: i64,
                #[default = 15] map: i64,
                #[default = 16] target: i64,
                #[default = 17] send: i64,
            ) -> Result<Vec<i64>, RpcError>;
            $($asyncness)? fn args(&self, args: Kind) -> Result<Kind, Args>;
            $($asyncness)? fn client(&self) -> Result<Method, RpcError>;
            $($asyncness)? fn remote(&self, remote: i64) -> Result<i64, RpcError>;
            $($asyncness)? fn over(&self) -> Result<(), RpcError>;
            $($asyncness)? fn construct_client(&self) -> Result<(), RpcError>;
            $($asyncness)? fn wire_name(&self) -> Result<(), RpcError>;
            $($asyncness)? fn send(&self, #[default = 1] send: i64) -> Result<i64, RpcError>;
            $($asyncness)? fn value(&self, #[default = 1] value: i64) -> Result<i64, RpcError>;
        }
    };
}

/// The bodies, shared by the sync and the async providers.
#[allow(clippy::too_many_arguments)]
pub fn method_body(
    method: i64, args: i64, client: Method, remote: i64, over: Kind, construct_client: i64,
    wire_name: i64, value: i64, result: i64, e: i64, err: i64, ok: i64, out: i64, inner: i64,
    request: i64, response: i64, this: i64, raw: i64, map: i64, target: i64, send: i64,
) -> Vec<i64> {
    vec![
        method, args, client.method, client.this, remote, over as i64, construct_client,
        wire_name, value, result, e, err, ok, out, inner, request, response, this, raw, map,
        target, send,
    ]
}

pub fn args_body(args: Kind) -> Result<Kind, Args> {
    match args {
        Kind::Method => Err(Args::Remote { message: "m".into(), details: Detail { method: 7 } }),
        Kind::Client => Err(Args::Client { message: "c".into() }),
        other => Ok(other),
    }
}

pub fn client_body() -> Method {
    Method { method: 1, args: 2, client: 3, remote: 4, value: 5, result: 6, e: 7, this: 8 }
}

pub struct Provider;

/// The provider of a trait of [`names_trait!`], sync or async.
#[allow(unused_macros)]
macro_rules! names_impl {
    ($name:ident, [$($attr:tt)*] $($asyncness:tt)?) => {
        $($attr)*
        #[allow(clippy::too_many_arguments)]
        impl $name for Provider {
            $($asyncness)? fn method(
                &self, method: i64, args: i64, client: Method, remote: i64, over: Kind,
                construct_client: i64, wire_name: i64, value: i64, result: i64, e: i64, err: i64,
                ok: i64, out: i64, inner: i64, request: i64, response: i64, this: i64, raw: i64,
                map: i64, target: i64, send: i64,
            ) -> Result<Vec<i64>, RpcError> {
                Ok(method_body(
                    method, args, client, remote, over, construct_client, wire_name, value,
                    result, e, err, ok, out, inner, request, response, this, raw, map, target,
                    send,
                ))
            }
            $($asyncness)? fn args(&self, args: Kind) -> Result<Kind, Args> {
                args_body(args)
            }
            $($asyncness)? fn client(&self) -> Result<Method, RpcError> {
                Ok(client_body())
            }
            $($asyncness)? fn remote(&self, remote: i64) -> Result<i64, RpcError> {
                Ok(remote)
            }
            $($asyncness)? fn over(&self) -> Result<(), RpcError> {
                Ok(())
            }
            $($asyncness)? fn construct_client(&self) -> Result<(), RpcError> {
                Ok(())
            }
            $($asyncness)? fn wire_name(&self) -> Result<(), RpcError> {
                Ok(())
            }
            $($asyncness)? fn send(&self, send: i64) -> Result<i64, RpcError> {
                Ok(send)
            }
            $($asyncness)? fn value(&self, value: i64) -> Result<i64, RpcError> {
                Ok(value)
            }
        }
    };
}

/// Serve `mount` with no authentication; its URL.
pub fn serve(mount: Mount) -> String {
    // SAFETY: called once, before any other thread of the process starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    let mounted = mount.build().expect("the serving checks pass");
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    listener.set_nonblocking(true).unwrap();
    std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build().unwrap();
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).unwrap();
            axum::serve(listener, mounted.routes::<()>()).await.unwrap();
        });
    });
    format!("http://127.0.0.1:{port}")
}

/// What `method` returns with every argument supplied, and with every
/// default left out.
pub const ALL: [i64; 22] = [1, 2, 1, 8, 4, 3, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21];
pub const DEFAULTS: [i64; 22] = [1, 2, 1, 8, 1, 6, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17];

/// The checks over a wire client's call builders; `$($aw)*` is `.await` for
/// an async wagon.
macro_rules! check {
    ($c:expr, $kind:ty, $method:expr, $err:ident $(, $aw:tt)?) => {{
        let c = $c;
        let full = c
            .method_call(1, 2, $method)
            .remote(4)
            .over(<$kind>::Remote)
            .construct_client(6)
            .wire_name(7)
            .value(8)
            .result(9)
            .e(10)
            .err(11)
            .ok(12)
            .out(13)
            .inner(14)
            .request(15)
            .response(16)
            .this(17)
            .raw(18)
            .map(19)
            .target(20)
            ._send(21)
            .send()
            $(.$aw)?
            .unwrap();
        assert_eq!(full, ALL.to_vec());
        assert_eq!(c.method_call(1, 2, $method).send()$(.$aw)?.unwrap(), DEFAULTS.to_vec());
        assert_eq!(c.args_call(<$kind>::Over).send()$(.$aw)?.unwrap(), <$kind>::Over);
        match c.args_call(<$kind>::Method).send()$(.$aw)? {
            Err($err::Remote { details, .. }) => assert_eq!(details.method, 7),
            other => panic!("{other:?}"),
        }
        match c.args_call(<$kind>::Client).send()$(.$aw)? {
            Err($err::Client { message }) => assert_eq!(message, "c"),
            other => panic!("{other:?}"),
        }
        assert_eq!(c.client_call().send()$(.$aw)?.unwrap().this, 8);
        assert_eq!(c.remote_call(5).send()$(.$aw)?.unwrap(), 5);
        c.over_call().send()$(.$aw)?.unwrap();
        c.construct_client_call().send()$(.$aw)?.unwrap();
        c.wire_name_call().send()$(.$aw)?.unwrap();
        assert_eq!(c.send_call().send()$(.$aw)?.unwrap(), 1);
        assert_eq!(c.send_call()._send(3).send()$(.$aw)?.unwrap(), 3);
        assert_eq!(c.value_call().send()$(.$aw)?.unwrap(), 1);
        assert_eq!(c.value_call().value(4).send()$(.$aw)?.unwrap(), 4);
    }};
}

/// The export of `T` is the description, byte for byte.
pub fn exports_the_description<T: ?Sized + caravan_rpc::__macro_support::export::Described>() {
    let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/matrix/internal-names.interface.json");
    let dir = tempfile::tempdir().unwrap();
    let wrote = exported::export_to::<T>(&dir.path().join("names.interface.json"), Some("1.0.0"))
        .expect("the export");
    assert!(std::fs::read(wrote).unwrap() == std::fs::read(&file).unwrap());
}
