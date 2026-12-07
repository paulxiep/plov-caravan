//! Integration tests for the `caravan-rpc` inproc registry, dispatch mode
//! selection, `#[wagon(local)]` / `#[wagon(identity)]`, and `WagonMetadata`.

#![allow(dead_code)]

use std::collections::HashMap;
use std::sync::Arc;

use caravan_rpc::peers::{
    PeerEntry, __clear_table_override_for_tests, __set_table_override_for_tests,
};
use caravan_rpc::{
    RpcError, WagonMetadata, client, is_provided, provide, try_client, wagon, wagon_metadata,
};

struct PeerOverride;

impl PeerOverride {
    fn set(entries: &[(&str, PeerEntry)]) -> Self {
        let mut map = HashMap::new();
        for (k, v) in entries {
            map.insert((*k).to_string(), v.clone());
        }
        __set_table_override_for_tests(map);
        Self
    }

    fn empty() -> Self {
        __set_table_override_for_tests(HashMap::new());
        Self
    }
}

impl Drop for PeerOverride {
    fn drop(&mut self) {
        __clear_table_override_for_tests();
    }
}

#[wagon]
trait Greeter: Send + Sync {
    fn greet(&self, name: String) -> Result<String, RpcError>;
}

struct ShoutGreeter;
impl Greeter for ShoutGreeter {
    fn greet(&self, name: String) -> Result<String, RpcError> {
        Ok(format!("HELLO, {}!", name.to_uppercase()))
    }
}

#[test]
fn provide_then_client_returns_registered_impl() {
    let _g = PeerOverride::empty();
    provide::<dyn Greeter>(Arc::new(ShoutGreeter));

    let g = client::<dyn Greeter>();
    assert_eq!(g.greet("world".to_string()).unwrap(), "HELLO, WORLD!");
    assert_eq!(
        wagon_metadata("Greeter"),
        Some(&WagonMetadata {
            interface_name: "Greeter",
            local_only: false,
        })
    );
}

#[wagon]
trait Adder: Send + Sync {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError>;
}

struct PlainAdder;
impl Adder for PlainAdder {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError> {
        Ok(a + b)
    }
}

struct BiasedAdder;
impl Adder for BiasedAdder {
    fn add(&self, a: i32, b: i32) -> Result<i32, RpcError> {
        Ok(a + b + 100)
    }
}

#[test]
fn re_provide_replaces_prior_impl() {
    let _g = PeerOverride::empty();
    provide::<dyn Adder>(Arc::new(PlainAdder));
    assert_eq!(client::<dyn Adder>().add(2, 3).unwrap(), 5);

    provide::<dyn Adder>(Arc::new(BiasedAdder));
    assert_eq!(client::<dyn Adder>().add(2, 3).unwrap(), 105);
}

#[wagon]
trait NeverRegistered: Send + Sync {
    fn unreachable(&self) -> Result<i32, RpcError>;
}

#[test]
#[should_panic(expected = "no impl registered")]
fn client_panics_when_no_impl_registered() {
    let _g = PeerOverride::empty();
    let _ = client::<dyn NeverRegistered>();
}

#[wagon]
trait OptionalSeam: Send + Sync {
    fn ping(&self) -> Result<String, RpcError>;
}

struct PingImpl;
impl OptionalSeam for PingImpl {
    fn ping(&self) -> Result<String, RpcError> {
        Ok("pong".to_string())
    }
}

#[test]
fn try_client_returns_none_when_no_impl_registered() {
    let _g = PeerOverride::empty();
    assert!(try_client::<dyn OptionalSeam>().is_none());
    assert!(!is_provided::<dyn OptionalSeam>());

    provide::<dyn OptionalSeam>(Arc::new(PingImpl));

    assert!(is_provided::<dyn OptionalSeam>());
    let s = try_client::<dyn OptionalSeam>().expect("just registered");
    assert_eq!(s.ping().unwrap(), "pong");
}

#[wagon]
trait InprocSeam: Send + Sync {
    fn value(&self) -> Result<i32, RpcError>;
}

struct InprocImpl;
impl InprocSeam for InprocImpl {
    fn value(&self) -> Result<i32, RpcError> {
        Ok(42)
    }
}

#[test]
fn inproc_mode_override_behaves_like_no_override() {
    let _g = PeerOverride::set(&[("InprocSeam", PeerEntry::Inproc)]);
    provide::<dyn InprocSeam>(Arc::new(InprocImpl));
    assert_eq!(client::<dyn InprocSeam>().value().unwrap(), 42);
}

#[wagon]
trait HttpSeam: Send + Sync {
    fn label(&self) -> Result<String, RpcError>;
}

struct HttpSeamLocal;
impl HttpSeam for HttpSeamLocal {
    fn label(&self) -> Result<String, RpcError> {
        Ok("local".to_string())
    }
}

#[test]
fn http_mode_override_returns_macro_generated_http_client() {
    let _g = PeerOverride::set(&[(
        "HttpSeam",
        PeerEntry::Http {
            url: "http://unreachable:9".to_string(),
        },
    )]);
    let local: Arc<dyn HttpSeam> = Arc::new(HttpSeamLocal);
    provide::<dyn HttpSeam>(Arc::clone(&local));

    let h = client::<dyn HttpSeam>();
    let h_ptr = Arc::as_ptr(&h) as *const ();
    let local_ptr = Arc::as_ptr(&local) as *const ();
    assert_ne!(h_ptr, local_ptr, "expected HttpClient adapter, got local");
}

#[wagon]
trait LambdaSeam: Send + Sync {
    fn anything(&self) -> Result<i32, RpcError>;
}

struct LambdaImpl;
impl LambdaSeam for LambdaImpl {
    fn anything(&self) -> Result<i32, RpcError> {
        Ok(7)
    }
}

#[test]
fn lambda_mode_override_returns_macro_generated_client() {
    let _g = PeerOverride::set(&[(
        "LambdaSeam",
        PeerEntry::Lambda {
            function_url: "https://abc.lambda-url.us-east-1.on.aws/".to_string(),
        },
    )]);
    let local: Arc<dyn LambdaSeam> = Arc::new(LambdaImpl);
    provide::<dyn LambdaSeam>(Arc::clone(&local));

    let h = client::<dyn LambdaSeam>();
    let h_ptr = Arc::as_ptr(&h) as *const ();
    let local_ptr = Arc::as_ptr(&local) as *const ();
    assert_ne!(
        h_ptr, local_ptr,
        "expected Lambda adapter from inventory factory, got local impl"
    );
}

#[wagon]
trait AlphaSeam: Send + Sync {
    fn tag(&self) -> Result<String, RpcError>;
}

#[wagon]
trait BetaSeam: Send + Sync {
    fn tag(&self) -> Result<String, RpcError>;
}

struct AlphaImpl;
impl AlphaSeam for AlphaImpl {
    fn tag(&self) -> Result<String, RpcError> {
        Ok("alpha".to_string())
    }
}

struct BetaImpl;
impl BetaSeam for BetaImpl {
    fn tag(&self) -> Result<String, RpcError> {
        Ok("beta".to_string())
    }
}

#[test]
fn distinct_traits_are_keyed_independently() {
    let _g = PeerOverride::empty();
    provide::<dyn AlphaSeam>(Arc::new(AlphaImpl));
    provide::<dyn BetaSeam>(Arc::new(BetaImpl));

    assert_eq!(client::<dyn AlphaSeam>().tag().unwrap(), "alpha");
    assert_eq!(client::<dyn BetaSeam>().tag().unwrap(), "beta");
}

#[wagon(local)]
trait LocalCounter: Send + Sync {
    fn get(&self) -> usize;
    fn incr(&self);
}

struct AtomicCounter(std::sync::atomic::AtomicUsize);
impl LocalCounter for AtomicCounter {
    fn get(&self) -> usize {
        self.0.load(std::sync::atomic::Ordering::SeqCst)
    }
    fn incr(&self) {
        self.0.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    }
}

#[wagon(identity)]
trait LegacyIdentitySeam: Send + Sync {
    fn peek(&self) -> &str;
}

#[test]
fn local_and_identity_wagons_register_metadata_and_run_inproc() {
    let _g = PeerOverride::empty();
    provide::<dyn LocalCounter>(Arc::new(AtomicCounter(0.into())));

    let a = client::<dyn LocalCounter>();
    let b = client::<dyn LocalCounter>();
    a.incr();
    b.incr();
    assert_eq!(a.get(), 2);
    assert_eq!(b.get(), 2);

    assert_eq!(
        wagon_metadata("LocalCounter"),
        Some(&WagonMetadata {
            interface_name: "LocalCounter",
            local_only: true,
        })
    );
    assert_eq!(
        wagon_metadata("LegacyIdentitySeam"),
        Some(&WagonMetadata {
            interface_name: "LegacyIdentitySeam",
            local_only: true,
        })
    );
}
