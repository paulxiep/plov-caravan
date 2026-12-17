//! A message nested as deep as the wire allows is read and written whatever
//! its type costs in stack: a struct of many fields that holds itself directly
//! needs far more than the 2 MiB a thread or a tokio worker has, so the codec
//! moves to a larger stack on the same thread. What an author can see of it is
//! nothing: the types need not be `Send`, each value is written once, and
//! thread-locals, the runtime and panics are as ever.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;
#[cfg(target_os = "linux")]
mod support;

use std::any::Any;
use std::cell::{Cell, RefCell};
use std::collections::BTreeMap;
use std::hint::black_box;
use std::panic::{AssertUnwindSafe, catch_unwind};
use std::rc::Rc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, OnceLock};
use std::thread::ThreadId;
use std::time::Instant;

use async_trait::async_trait;
use caravan_rpc::codec::{self, CodecError};
use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::de::DeserializeOwned;
use serde::ser::SerializeStruct;
use serde::{Deserialize, Deserializer, Serialize, Serializer};

/// A struct with the fields named and `next`, which holds the struct itself.
macro_rules! chain {
    ($name:ident { $($field:ident: $ty:ty,)* }) => {
        #[derive(Debug, Default, Serialize, Deserialize, WireShape)]
        pub struct $name {
            $(pub $field: $ty,)*
            pub next: Option<Box<$name>>,
        }

        impl Chain for $name {
            fn around(next: Option<Box<Self>>) -> Self {
                Self { next, ..Self::default() }
            }

            fn next(&self) -> Option<&Self> {
                self.next.as_deref()
            }
        }
    };
}

trait Chain: Sized {
    fn around(next: Option<Box<Self>>) -> Self;
    fn next(&self) -> Option<&Self>;

    /// `levels` of them, one in the other.
    fn of(levels: usize) -> Self {
        (1..levels).fold(Self::around(None), |inner, _| {
            Self::around(Some(Box::new(inner)))
        })
    }

    fn levels(&self) -> usize {
        std::iter::successors(Some(self), |c| c.next()).count()
    }
}

chain!(Mixed {
    f1: String, f2: i64, f3: f64, f4: Option<String>, f5: bool, f6: Option<Vec<String>>,
    f7: caravan_rpc::Bytes, f8: Option<i64>, f9: i64, f10: String, f11: String, f12: String,
    f13: Option<bool>, f14: Option<f64>, f15: String, f16: Option<BTreeMap<String, i64>>,
    f17: Option<caravan_rpc::Bytes>, f18: bool, f19: Option<String>,
});

chain!(Wide {
    f1: Option<String>, f2: Option<String>, f3: Option<String>, f4: Option<String>,
    f5: Option<String>, f6: Option<String>, f7: Option<String>, f8: Option<String>,
    f9: Option<String>, f10: Option<String>, f11: Option<String>, f12: Option<String>,
    f13: Option<String>, f14: Option<String>, f15: Option<String>, f16: Option<String>,
    f17: Option<String>, f18: Option<String>, f19: Option<String>, f20: Option<String>,
    f21: Option<String>, f22: Option<String>, f23: Option<String>, f24: Option<String>,
    f25: Option<String>, f26: Option<String>, f27: Option<String>, f28: Option<String>,
    f29: Option<String>, f30: Option<String>, f31: Option<String>, f32: Option<String>,
    f33: Option<String>, f34: Option<String>, f35: Option<String>, f36: Option<String>,
    f37: Option<String>, f38: Option<String>, f39: Option<String>, f40: Option<String>,
    f41: Option<String>, f42: Option<String>, f43: Option<String>, f44: Option<String>,
    f45: Option<String>, f46: Option<String>, f47: Option<String>, f48: Option<String>,
    f49: Option<String>, f50: Option<String>, f51: Option<String>, f52: Option<String>,
    f53: Option<String>, f54: Option<String>, f55: Option<String>, f56: Option<String>,
    f57: Option<String>, f58: Option<String>, f59: Option<String>, f60: Option<String>,
    f61: Option<String>, f62: Option<String>, f63: Option<String>, f64: Option<String>,
    f65: Option<String>, f66: Option<String>, f67: Option<String>, f68: Option<String>,
    f69: Option<String>, f70: Option<String>, f71: Option<String>, f72: Option<String>,
    f73: Option<String>, f74: Option<String>, f75: Option<String>, f76: Option<String>,
    f77: Option<String>, f78: Option<String>, f79: Option<String>, f80: Option<String>,
    f81: Option<String>, f82: Option<String>, f83: Option<String>, f84: Option<String>,
    f85: Option<String>, f86: Option<String>, f87: Option<String>, f88: Option<String>,
    f89: Option<String>, f90: Option<String>, f91: Option<String>, f92: Option<String>,
    f93: Option<String>, f94: Option<String>, f95: Option<String>, f96: Option<String>,
    f97: Option<String>, f98: Option<String>, f99: Option<String>,
});

#[derive(Debug, WagonError)]
pub enum MixedError {
    Broken { message: String, details: Mixed },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum WideError {
    Broken { message: String, details: Wide },
    Other(RpcError),
}

/// Two wagons of one shape, with a sync and an async client.
macro_rules! links {
    ($sync:ident, $asynchronous:ident, $chain:ident, $error:ident) => {
        #[wagon]
        pub trait $sync: Send + Sync {
            /// The chain as it was decoded.
            fn echo(&self, chain: $chain) -> Result<$chain, $error>;
            /// Fails with the chain as its details.
            fn refuse(&self, chain: $chain) -> Result<(), $error>;
        }

        #[wagon]
        #[async_trait]
        pub trait $asynchronous: Send + Sync {
            async fn echo(&self, chain: $chain) -> Result<$chain, $error>;
            async fn refuse(&self, chain: $chain) -> Result<(), $error>;
        }

        impl $sync for Provider {
            fn echo(&self, chain: $chain) -> Result<$chain, $error> {
                Ok(chain)
            }

            fn refuse(&self, chain: $chain) -> Result<(), $error> {
                let message = "broken".to_string();
                Err($error::Broken {
                    message,
                    details: chain,
                })
            }
        }

        #[async_trait]
        impl $asynchronous for Provider {
            async fn echo(&self, chain: $chain) -> Result<$chain, $error> {
                Ok(chain)
            }

            async fn refuse(&self, chain: $chain) -> Result<(), $error> {
                let message = "broken".to_string();
                Err($error::Broken {
                    message,
                    details: chain,
                })
            }
        }
    };
}

struct Provider;

links!(MixedLinks, MixedFlow, Mixed, MixedError);
links!(WideLinks, WideFlow, Wide, WideError);

/// A chain whose links are shared, so neither `Send` nor `Sync`, and whose
/// count is read through a shared reference.
#[derive(Debug, Serialize, Deserialize)]
pub struct Shared {
    n: Cell<i64>,
    #[serde(with = "shared")]
    next: Option<Rc<Shared>>,
}

mod shared {
    use super::*;

    pub fn serialize<S: Serializer>(v: &Option<Rc<Shared>>, s: S) -> Result<S::Ok, S::Error> {
        v.as_deref().serialize(s)
    }

    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<Option<Rc<Shared>>, D::Error> {
        Ok(Option::<Box<Shared>>::deserialize(d)?.map(Rc::from))
    }
}

impl Shared {
    fn of(levels: usize) -> Self {
        let one = |n: usize, next| Shared {
            n: Cell::new(n as i64),
            next,
        };
        (2..=levels).fold(one(1, None), |inner, n| one(n, Some(Rc::new(inner))))
    }

    /// `levels` of them, counted down from the outermost.
    fn is(&self, levels: usize) -> bool {
        let counts = std::iter::successors(Some(self), |s| s.next.as_deref()).map(|s| s.n.get());
        counts.eq((1..=levels as i64).rev())
    }
}

#[wagon]
pub trait SharedLinks: Send + Sync {
    /// An argument that is not `Sync`, and a result that is not `Send`.
    fn length(&self, cells: Cells) -> Result<i64, RpcError>;
    fn make(&self, levels: usize) -> Result<Shared, RpcError>;
}

#[wagon]
#[async_trait]
pub trait SharedFlow: Send + Sync {
    async fn make(&self, levels: usize) -> Result<Shared, RpcError>;
}

/// An argument a provider takes must be `Send`, so its links are boxes.
#[derive(Debug, Serialize, Deserialize)]
pub struct Cells {
    n: Cell<i64>,
    next: Option<Box<Cells>>,
}

impl Cells {
    /// `levels` of them, each holding 1.
    fn of(levels: usize) -> Self {
        let one = |next| Cells {
            n: Cell::new(1),
            next,
        };
        (1..levels).fold(one(None), |inner, _| one(Some(Box::new(inner))))
    }
}

impl SharedLinks for Provider {
    fn length(&self, cells: Cells) -> Result<i64, RpcError> {
        Ok(std::iter::successors(Some(&cells), |c| c.next.as_deref())
            .map(|c| c.n.get())
            .sum())
    }

    fn make(&self, levels: usize) -> Result<Shared, RpcError> {
        Ok(Shared::of(levels))
    }
}

#[async_trait]
impl SharedFlow for Provider {
    async fn make(&self, levels: usize) -> Result<Shared, RpcError> {
        Ok(Shared::of(levels))
    }
}

/// The address of every wagon here, served by tokio workers of their default
/// stack.
fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn MixedLinks>(Arc::new(Provider));
        provide::<dyn MixedFlow>(Arc::new(Provider));
        provide::<dyn WideLinks>(Arc::new(Provider));
        provide::<dyn WideFlow>(Arc::new(Provider));
        provide::<dyn SharedLinks>(Arc::new(Provider));
        provide::<dyn SharedFlow>(Arc::new(Provider));
        provide::<dyn CostlyLinks>(Arc::new(Provider));
        loopback::serve_mount(
            Mount::new()
                .interface::<dyn MixedLinks>()
                .interface::<dyn MixedFlow>()
                .interface::<dyn WideLinks>()
                .interface::<dyn WideFlow>()
                .interface::<dyn SharedLinks>()
                .interface::<dyn SharedFlow>()
                .interface::<dyn CostlyLinks>(),
        )
    })
}

/// A client of one of them.
macro_rules! client {
    ($wagon:ident) => {
        client_with::<dyn $wagon>(ClientOptions::new().url(base())).expect("the client")
    };
}

/// The stack of a tokio worker and of a `std::thread` unless told otherwise.
const STACK: usize = 2 * 1024 * 1024;

/// So little that the rest of a deep value is always written elsewhere. Under
/// a quarter of [`STACK`], since glibc may hand a new thread the stack of an
/// ended one up to four times the size asked for.
const SMALL: usize = 384 * 1024;

fn on_a_thread(stack: usize, f: impl FnOnce() + Send + 'static) {
    let thread = std::thread::Builder::new().stack_size(stack).spawn(f);
    thread.expect("a thread").join().expect("the thread ends");
}

/// Call `f` with about `left` bytes of this thread's stack left.
fn with_left(left: usize, f: impl FnOnce()) {
    if stacker::remaining_stack().expect("how much is left") <= left {
        return f();
    }
    let held = [0_u8; 4096];
    black_box(&held);
    with_left(left, f);
    black_box(&held);
}

fn runtime(stack: usize) -> tokio::runtime::Runtime {
    tokio::runtime::Builder::new_multi_thread()
        .thread_stack_size(stack)
        .enable_all()
        .build()
        .expect("a runtime")
}

/// Runs a client on a worker of [`STACK`]. One runtime serves every test: the
/// SDK keeps one async HTTP client for the process, whose idle connections end
/// with the runtime that opened them.
fn on_a_worker(f: impl Future<Output = ()> + Send + 'static) {
    static RUNTIME: OnceLock<tokio::runtime::Runtime> = OnceLock::new();
    let runtime = RUNTIME.get_or_init(|| runtime(STACK));
    runtime.block_on(runtime.spawn(f)).expect("the task ends");
}

/// An argument and details nest 254 deep in a message of 256.
const DEEP: usize = 254;

/// As argument, result and details, read and written on both sides, with a
/// client on a thread and one on a tokio worker.
macro_rules! whole_depth {
    ($thread:ident, $worker:ident, $sync:ident, $asynchronous:ident, $chain:ident, $error:ident) => {
        #[test]
        fn $thread() {
            on_a_thread(STACK, || {
                let client = client!($sync);
                assert_eq!(
                    client.echo($chain::of(DEEP)).expect("the echo").levels(),
                    DEEP
                );
                match client.refuse($chain::of(DEEP)) {
                    Err($error::Broken { details, .. }) => assert_eq!(details.levels(), DEEP),
                    _ => panic!("expected the declared error"),
                }
            });
        }

        #[test]
        fn $worker() {
            let client = client!($asynchronous);
            on_a_worker(async move {
                assert_eq!(
                    client
                        .echo($chain::of(DEEP))
                        .await
                        .expect("the echo")
                        .levels(),
                    DEEP
                );
                match client.refuse($chain::of(DEEP)).await {
                    Err($error::Broken { details, .. }) => assert_eq!(details.levels(), DEEP),
                    _ => panic!("expected the declared error"),
                }
            });
        }
    };
}

whole_depth!(
    twenty_fields_on_a_thread,
    twenty_fields_on_a_worker,
    MixedLinks,
    MixedFlow,
    Mixed,
    MixedError
);
whole_depth!(
    a_hundred_fields_on_a_thread,
    a_hundred_fields_on_a_worker,
    WideLinks,
    WideFlow,
    Wide,
    WideError
);

#[test]
fn a_type_need_not_be_send_or_sync() {
    for levels in [3, DEEP] {
        on_a_thread(STACK, move || {
            let cells = Cells::of(levels);
            assert_eq!(client!(SharedLinks).length(cells).unwrap(), levels as i64);
            assert!(client!(SharedLinks).make(levels).unwrap().is(levels));
        });
        let client = client!(SharedFlow);
        on_a_worker(async move {
            assert!(client.make(levels).await.unwrap().is(levels));
        });
    }
}

// ---------------------------------------------------------------------------
// What an author's own serde code sees at the bottom of a deep value
// ---------------------------------------------------------------------------

thread_local! {
    static MARK: Cell<u32> = const { Cell::new(0) };
}

/// Where code runs: its thread, a thread-local of it, and the runtime.
fn surroundings() -> (ThreadId, u32, bool) {
    let runtime = tokio::runtime::Handle::try_current().is_ok();
    (std::thread::current().id(), MARK.get(), runtime)
}

/// The tests below are about code that runs there.
fn on_the_larger_stack() {
    let left = stacker::remaining_stack();
    assert!(left.is_some_and(|left| left > 4 * STACK), "{left:?} left");
}

/// Runs one action when it is read or written.
#[derive(Default)]
struct Probe(Option<Box<dyn Fn() -> Result<(), String>>>);

thread_local! {
    static READ: RefCell<Probe> = RefCell::new(Probe::default());
}

#[derive(Default, Serialize, Deserialize)]
struct Holder {
    next: Option<Box<Holder>>,
    probe: Option<Probe>,
}

impl Serialize for Probe {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        if let Some(act) = &self.0 {
            on_the_larger_stack();
            act().map_err(serde::ser::Error::custom)?;
        }
        s.serialize_bool(true)
    }
}

impl<'de> Deserialize<'de> for Probe {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        bool::deserialize(d)?;
        on_the_larger_stack();
        READ.with_borrow(|p| p.0.as_ref().map_or(Ok(()), |act| act()))
            .map_err(serde::de::Error::custom)?;
        Ok(Probe::default())
    }
}

/// `Holder`s around a probe, as deep as a value may be.
fn holding(probe: Probe) -> Holder {
    let inner = Holder {
        probe: Some(probe),
        ..Holder::default()
    };
    (1..DEEP).fold(inner, |inner, _| Holder {
        next: Some(Box::new(inner)),
        ..Holder::default()
    })
}

/// Read and write the probe at the bottom, doing `act` each time.
fn round(act: impl Fn() -> Result<(), String> + Clone + 'static) -> [Result<(), CodecError>; 2] {
    READ.set(Probe::default());
    let written = codec::to_wire_value(&holding(Probe(Some(Box::new(act.clone())))));
    let text = written
        .as_ref()
        .ok()
        .map(ToString::to_string)
        .unwrap_or_else(|| {
            codec::to_wire_value(&holding(Probe::default()))
                .unwrap()
                .to_string()
        });
    READ.set(Probe(Some(Box::new(act))));
    [written.map(|_| ()), read::<Holder>(&text).map(|_| ())]
}

fn read<T: DeserializeOwned>(text: &str) -> Result<T, CodecError> {
    codec::from_wire_str(text)
}

#[test]
fn an_authors_code_runs_once_and_where_it_was_called() {
    let runtime = runtime(SMALL);
    let task = runtime.spawn(async {
        MARK.set(7);
        let here = surroundings();
        assert!(here.2, "on a runtime");
        static CALLS: AtomicUsize = AtomicUsize::new(0);
        let act = move || {
            assert_eq!(surroundings(), here);
            CALLS.fetch_add(1, Ordering::SeqCst);
            Ok(())
        };
        for result in round(act) {
            result.unwrap();
        }
        assert_eq!(
            CALLS.load(Ordering::SeqCst),
            2,
            "once written and once read"
        );
    });
    runtime.block_on(task).expect("the task ends");
}

#[test]
fn an_authors_error_and_panic_arrive_as_they_were() {
    on_a_thread(SMALL, || {
        for result in round(|| Err("the author's reason".to_string())) {
            let error = result.unwrap_err().to_string();
            assert!(error.starts_with("the author's reason"), "{error}");
        }
        let text = codec::to_wire_value(&holding(Probe::default()))
            .unwrap()
            .to_string();
        let panics = || -> Result<(), String> { std::panic::panic_any(7_u8) };
        let written = catch_unwind(AssertUnwindSafe(|| {
            codec::to_wire_value(&holding(Probe(Some(Box::new(panics)))))
        }));
        READ.set(Probe(Some(Box::new(panics))));
        let read = catch_unwind(|| read::<Holder>(&text));
        for payload in [written.err().unwrap(), read.err().unwrap()] {
            let payload: Box<dyn Any + Send> = payload;
            assert_eq!(payload.downcast_ref::<u8>(), Some(&7));
        }
        // The thread goes on reading and writing deep values.
        for result in round(|| Ok(())) {
            result.unwrap();
        }
    });
}

/// The usual way to write an iterator as a list: there is nothing left for a
/// second time.
struct Once<I>(RefCell<Option<I>>);

impl<I: Iterator<Item = i64>> Serialize for Once<I> {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        on_the_larger_stack();
        s.collect_seq(self.0.take().into_iter().flatten())
    }
}

#[derive(Serialize)]
struct Ending<T> {
    next: Option<Box<Ending<T>>>,
    end: Option<T>,
}

#[test]
fn a_value_that_can_be_written_once_is_written_whole() {
    on_a_thread(SMALL, || {
        let around = |next, end| Ending { next, end };
        let last = around(None, Some(Once(RefCell::new(Some(1..=3)))));
        let value = (2..DEEP).fold(last, |inner, _| around(Some(Box::new(inner)), None));
        let text = codec::to_wire_value(&value).unwrap().to_string();
        assert!(text.contains("\"end\":[1,2,3]"));
    });
}

// ---------------------------------------------------------------------------
// How much a level may cost
// ---------------------------------------------------------------------------

/// A struct of `Option<String>` fields and `next`, which holds the struct.
macro_rules! options {
    ($name:ident { $($field:ident)* }) => {
        chain!($name { $($field: Option<String>,)* });
    };
}

options!(Wide300 {
    f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11 f12 f13 f14 f15 f16 f17 f18 f19 f20
    f21 f22 f23 f24 f25 f26 f27 f28 f29 f30 f31 f32 f33 f34 f35 f36 f37 f38 f39 f40
    f41 f42 f43 f44 f45 f46 f47 f48 f49 f50 f51 f52 f53 f54 f55 f56 f57 f58 f59 f60
    f61 f62 f63 f64 f65 f66 f67 f68 f69 f70 f71 f72 f73 f74 f75 f76 f77 f78 f79 f80
    f81 f82 f83 f84 f85 f86 f87 f88 f89 f90 f91 f92 f93 f94 f95 f96 f97 f98 f99 f100
    f101 f102 f103 f104 f105 f106 f107 f108 f109 f110 f111 f112 f113 f114 f115 f116 f117 f118 f119 f120
    f121 f122 f123 f124 f125 f126 f127 f128 f129 f130 f131 f132 f133 f134 f135 f136 f137 f138 f139 f140
    f141 f142 f143 f144 f145 f146 f147 f148 f149 f150 f151 f152 f153 f154 f155 f156 f157 f158 f159 f160
    f161 f162 f163 f164 f165 f166 f167 f168 f169 f170 f171 f172 f173 f174 f175 f176 f177 f178 f179 f180
    f181 f182 f183 f184 f185 f186 f187 f188 f189 f190 f191 f192 f193 f194 f195 f196 f197 f198 f199 f200
    f201 f202 f203 f204 f205 f206 f207 f208 f209 f210 f211 f212 f213 f214 f215 f216 f217 f218 f219 f220
    f221 f222 f223 f224 f225 f226 f227 f228 f229 f230 f231 f232 f233 f234 f235 f236 f237 f238 f239 f240
    f241 f242 f243 f244 f245 f246 f247 f248 f249 f250 f251 f252 f253 f254 f255 f256 f257 f258 f259 f260
    f261 f262 f263 f264 f265 f266 f267 f268 f269 f270 f271 f272 f273 f274 f275 f276 f277 f278 f279 f280
    f281 f282 f283 f284 f285 f286 f287 f288 f289 f290 f291 f292 f293 f294 f295 f296 f297 f298 f299 f300
});

options!(Part {
    f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11 f12 f13 f14 f15 f16 f17 f18 f19
});

// Structs and arrays held without a `Box` or a `Vec` are copied with the rest.
chain!(Parts {
    p1: Part, p2: Part, p3: Part, p4: Part, p5: Part, p6: Part, p7: Part, p8: Part, p9: Part,
    p10: Part, p11: Part, p12: Part, p13: Part, p14: Part, p15: Part, p16: Part, p17: Part,
    p18: Part, p19: Part, p20: Part,
});

#[derive(Default, Serialize, Deserialize)]
struct Grid {
    grid: [[f64; 32]; 32],
    next: Option<Box<Grid>>,
}

/// Bytes held in place, sent as one string. The calls around the levels copy
/// them as often as a level does, and the text shows no level for them.
struct Block([u8; 10 * 1024]);

impl Default for Block {
    fn default() -> Self {
        Block([0; 10 * 1024])
    }
}

impl Serialize for Block {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        s.serialize_bytes(&self.0)
    }
}

impl<'de> Deserialize<'de> for Block {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let bytes = caravan_rpc::Bytes::deserialize(d)?;
        let held = bytes.as_ref().try_into();
        held.map(Block).map_err(serde::de::Error::custom)
    }
}

#[derive(Default, Serialize, Deserialize)]
struct Blocks {
    block: Block,
    next: Option<Box<Blocks>>,
}

/// Holds `COST` bytes of the stack while a level is read and while it is
/// written: with what serde takes beside it, close to what a level may cost.
#[derive(Default)]
pub struct Costly {
    next: Option<Box<Costly>>,
}

const COST: usize = 248 * 1024;

#[derive(Deserialize)]
#[serde(rename = "Costly")]
struct CostlyFields {
    next: Option<Box<Costly>>,
}

impl Serialize for Costly {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        let held = [0_u8; COST];
        black_box(&held);
        let mut fields = s.serialize_struct("Costly", 1)?;
        fields.serialize_field("next", &self.next)?;
        black_box(&held);
        fields.end()
    }
}

impl<'de> Deserialize<'de> for Costly {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let held = [0_u8; COST];
        black_box(&held);
        let CostlyFields { next } = Deserialize::deserialize(d)?;
        black_box(&held);
        Ok(Costly { next })
    }
}

macro_rules! linked {
    ($($name:ident)*) => {$(
        impl Chain for $name {
            fn around(next: Option<Box<Self>>) -> Self {
                Self { next, ..Self::default() }
            }

            fn next(&self) -> Option<&Self> {
                self.next.as_deref()
            }
        }
    )*};
}

linked!(Grid Blocks Costly);

/// Writes and reads `levels` of `T` on a thread of `stack` bytes. An overflow
/// ends the process.
fn goes_both_ways<T: Chain + Serialize + DeserializeOwned>(stack: usize, levels: usize) {
    on_a_thread(stack, move || {
        let text = codec::to_wire_value(&T::of(levels)).unwrap().to_string();
        assert_eq!(read::<T>(&text).unwrap().levels(), levels);
    });
}

/// On a small stack, about where 2 MiB and 8 MiB end, and at the limits of the
/// depth: a rule that takes a level to cost less fails one of them.
#[test]
fn a_level_may_cost_256_kib_at_any_depth() {
    for stack in [SMALL, STACK, 4 * STACK] {
        for levels in [1, 3, 5, 6, 7, 8, 9, 12, 24, 25, 30, 31, 32, 60, 254, 256] {
            goes_both_ways::<Costly>(stack, levels);
            goes_both_ways::<Blocks>(stack, levels);
        }
    }
}

/// Wherever the caller's stack ends on the way down.
#[test]
fn a_write_may_start_with_any_stack_left() {
    for left in (1024..1024 + 256).step_by(16) {
        on_a_thread(STACK, move || {
            with_left(left * 1024, || assert!(codec::to_wire_value(&Costly::of(8)).is_ok()));
        });
    }
}

#[test]
fn wide_types_go_both_ways_at_any_depth() {
    for levels in [7, 8, 12, 24, 25, 60, 254] {
        goes_both_ways::<Wide>(STACK, levels);
        goes_both_ways::<Wide300>(STACK, levels);
        goes_both_ways::<Parts>(STACK, levels);
        goes_both_ways::<Grid>(STACK, levels);
    }
}

/// The codec goes to a new stack once for a value, not for each thing a list
/// holds, wherever the caller's stack ends.
#[test]
fn a_long_list_is_written_on_one_stack() {
    let time = |stack| {
        let (tx, rx) = std::sync::mpsc::channel();
        on_a_thread(stack, move || {
            let long = serde_json::Value::from(vec![true; 200_000]);
            for levels in [1, 7, 24, 200] {
                let deep = (1..levels).fold(long.clone(), |v, _| serde_json::Value::Array(vec![v]));
                let started = Instant::now();
                codec::to_wire_value(&deep).unwrap();
                tx.send(started.elapsed()).unwrap();
            }
        });
        rx.iter().max().unwrap()
    };
    let (small, large) = (time(SMALL), time(8 * STACK));
    assert!(small < 8 * large, "{small:?} on a small stack, {large:?} on a large one");
}

#[wagon]
pub trait CostlyLinks: Send + Sync {
    fn length(&self, costly: Costly) -> Result<i64, RpcError>;
}

impl CostlyLinks for Provider {
    fn length(&self, costly: Costly) -> Result<i64, RpcError> {
        Ok(costly.levels() as i64)
    }
}

/// Where the system gives no memory for a stack, what needs one fails as an
/// error of the side that needs it, and what does not goes on.
#[cfg(target_os = "linux")]
#[test]
fn without_memory_for_a_stack_a_call_fails_with_an_error() {
    const NAME: &str = "without_memory_for_a_stack_a_call_fails_with_an_error";
    const LIMIT_KIB: usize = 1024 * 1024;
    const REFUSED: &str = "no memory for a stack of ";
    if !support::child(NAME) {
        let child = support::command(NAME, &[]);
        let mut limited = std::process::Command::new("sh");
        limited
            .args(["-c", &format!("ulimit -v {LIMIT_KIB} && exec \"$@\""), "sh"])
            .arg(child.get_program())
            .args(child.get_args())
            .env_clear()
            .envs(child.get_envs().filter_map(|(name, value)| Some((name, value?))))
            // glibc would set 64 MiB aside for each thread.
            .env("MALLOC_ARENA_MAX", "1");
        support::assert_exit(&support::output(&mut limited), 0);
        return;
    }
    let text = codec::to_wire_value(&Costly::of(DEEP)).unwrap().to_string();
    let links = client!(SharedLinks);
    assert_eq!(links.length(Cells::of(DEEP)).unwrap(), DEEP as i64);

    // Take the address space, but for less than a stack for every level.
    let status = std::fs::read_to_string("/proc/self/status").unwrap();
    let size = status.lines().find_map(|l| l.strip_prefix("VmSize:")).unwrap();
    let used: usize = size.trim().trim_end_matches(" kB").parse().unwrap();
    let taken = Vec::<u8>::with_capacity((LIMIT_KIB - used - 40 * 1024) * 1024);

    on_a_thread(STACK, move || {
        let refused = read::<Costly>(&text).err().unwrap().to_string();
        assert!(refused.starts_with(REFUSED), "{refused}");
        let refused = codec::to_wire_value(&Costly::of(DEEP)).unwrap_err().to_string();
        assert!(refused.starts_with(REFUSED), "{refused}");

        // Writing an argument, reading one, and reading a result.
        match client!(CostlyLinks).length(Costly::of(DEEP)) {
            Err(RpcError::Contract(e)) => {
                assert_eq!((e.status, e.code.as_str()), (0, "bad-argument"), "{e:?}");
                let argument = format!("argument \"costly\": {REFUSED}");
                assert!(e.message.starts_with(&argument), "{e:?}");
            }
            other => panic!("{other:?}"),
        }
        match links.length(Cells::of(DEEP)) {
            Err(RpcError::Transport(e)) => {
                assert_eq!((e.status, e.code.as_str()), (500, "internal"), "{e:?}");
                assert!(e.message.starts_with(REFUSED), "{e:?}");
            }
            other => panic!("{other:?}"),
        }
        match links.make(DEEP) {
            Err(RpcError::Transport(e)) => {
                assert_eq!(e.status, 200, "{e:?}");
                assert!(e.message.contains(REFUSED), "{e:?}");
            }
            other => panic!("{other:?}"),
        }
        assert!(links.make(3).unwrap().is(3));
    });
    // With too little left to start a write on, what fits is written there.
    let deep = (0..DEEP).fold(serde_json::Value::Null, |v, _| serde_json::Value::Array(vec![v]));
    on_a_thread(STACK, move || {
        with_left(384 * 1024, || assert!(codec::to_wire_value(&Cells::of(5)).is_ok()));
        let args = |value| serde_json::Map::from_iter([("v".to_string(), value)]);
        let (flat, deep) = (args(true.into()), args(deep));
        with_left(96 * 1024, || {
            assert!(codec::encode_request_envelope(&flat).is_ok());
            let refused = codec::encode_request_envelope(&deep).unwrap_err().to_string();
            assert!(refused.starts_with(REFUSED), "{refused}");
        });
    });
    black_box(&taken);
}
