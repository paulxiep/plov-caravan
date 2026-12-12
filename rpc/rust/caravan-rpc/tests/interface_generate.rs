//! `include_interface!`: code generated from interface descriptions.
//!
//! 1. The corpus: every accepted description of the shared fixtures, the
//!    `Conformance` descriptions, and this crate's own adversarial
//!    descriptions (`tests/generate/`). Each generates code that compiles, and
//!    exporting the generated trait gives back the file's bytes exactly. Two
//!    accepted fixtures are beyond this SDK and refused, with the messages the
//!    compile-fail cases `tests/trybuild/fail/generate_*` pin; the test
//!    accounts for every accepted fixture as generated or refused.
//! 2. The Rust names the generator chooses, pinned.
//! 3. Calls through generated code: a generated provider and a generated
//!    caller in two processes, with the provider's requests captured.
//! 4. The reserved-names fixture served by a hand-written provider and called
//!    by a generated caller.
//!
//! The processes of 3 and 4 are binaries of a crate built here, not this test
//! binary: a process refuses to start when it holds two described wagons with
//! one interface name, and the corpus holds many named `Sample`.
//!
//! Nothing here writes into the repository.

use std::collections::BTreeSet;
use std::fs;
use std::io::{BufRead, BufReader};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStdout, Command, Stdio};
use std::sync::OnceLock;

use caravan_rpc::__macro_support::shape::WireType;
use caravan_rpc::{ExportError, RpcError, RpcRemoteError};
use serde_json::{Value, json};

// Each export is read back by the reader (and kept for the kit when asked).
mod exported;
use exported::export_to;

type Export = fn(&Path, Option<&str>) -> Result<PathBuf, ExportError>;

// ---------------------------------------------------------------------------
// 1. The corpus
// ---------------------------------------------------------------------------

macro_rules! corpus {
    ($($module:ident :: $trait:ident = $path:literal;)*) => {
        $(
            #[allow(dead_code)]
            mod $module {
                caravan_rpc::include_interface!($path);
            }
        )*
        /// Each description generated, by its path from this file, with the
        /// export of the trait generated from it.
        const CORPUS: &[(&str, Export)] = &[$(($path, export_to::<dyn $module::$trait>),)*];
    };
}

corpus! {
    // The shared canonical fixtures.
    comments::Comments = "../../../../conformance/wire/testdata/canonical/accept/comments.interface.json";
    enum_composed::Sample = "../../../../conformance/wire/testdata/canonical/accept/enum-composed-decomposed.interface.json";
    enum_utf16::Sample = "../../../../conformance/wire/testdata/canonical/accept/enum-utf16-order.interface.json";
    escape_backslash::Sample = "../../../../conformance/wire/testdata/canonical/accept/escape-backslash.interface.json";
    escape_control::Sample = "../../../../conformance/wire/testdata/canonical/accept/escape-control.interface.json";
    escape_quote::Sample = "../../../../conformance/wire/testdata/canonical/accept/escape-quote.interface.json";
    integer_max::Sample = "../../../../conformance/wire/testdata/canonical/accept/integer-max.interface.json";
    integer_min::Sample = "../../../../conformance/wire/testdata/canonical/accept/integer-min.interface.json";
    map_keys_integer_like::Sample = "../../../../conformance/wire/testdata/canonical/accept/map-keys-integer-like.interface.json";
    map_keys_utf16::Sample = "../../../../conformance/wire/testdata/canonical/accept/map-keys-utf16-order.interface.json";
    minimal::Sample = "../../../../conformance/wire/testdata/canonical/accept/minimal.interface.json";
    non_ascii::Sample = "../../../../conformance/wire/testdata/canonical/accept/non-ascii-literal.interface.json";
    number_0_1::Sample = "../../../../conformance/wire/testdata/canonical/accept/number-0-1.interface.json";
    number_1::Sample = "../../../../conformance/wire/testdata/canonical/accept/number-1.interface.json";
    number_1e21::Sample = "../../../../conformance/wire/testdata/canonical/accept/number-1e21.interface.json";
    number_negative_zero::Sample = "../../../../conformance/wire/testdata/canonical/accept/number-negative-zero.interface.json";
    number_ties::Numbers = "../../../../conformance/wire/testdata/canonical/accept/number-ties.interface.json";
    optional_fields::Sample = "../../../../conformance/wire/testdata/canonical/accept/optional-fields.interface.json";
    params_order::Sample = "../../../../conformance/wire/testdata/canonical/accept/params-declared-order.interface.json";
    reserved_names::Names = "../../../../conformance/wire/testdata/canonical/accept/reserved-names.interface.json";
    // The shared schema fixtures that are accepted.
    schema_bytes::Sample = "../../../../testdata/interface/schema/accept/bytes-lists-maps.interface.json";
    schema_errors::Sample = "../../../../testdata/interface/schema/accept/declared-errors.interface.json";
    schema_defaults::Sample = "../../../../testdata/interface/schema/accept/defaults.interface.json";
    schema_empty::Sample = "../../../../testdata/interface/schema/accept/empty-methods.interface.json";
    schema_named::Sample = "../../../../testdata/interface/schema/accept/named-types.interface.json";
    schema_scalars::Sample = "../../../../testdata/interface/schema/accept/scalars.interface.json";
    schema_omittable::Sample = "../../../../testdata/interface/schema/accept/struct-all-omittable.interface.json";
    schema_version_largest::Edge = "../../../../testdata/interface/schema/accept/version-largest.interface.json";
    schema_version_zero::Sample = "../../../../testdata/interface/schema/accept/version-zero.interface.json";
    // The shared semantic fixtures that are accepted.
    camel_forms::Sample = "../../../../testdata/interface/semantic/camel-forms-distinct.interface.json";
    default_before_required::Sample = "../../../../testdata/interface/semantic/default-before-required.interface.json";
    default_bytes::Sample = "../../../../testdata/interface/semantic/default-bytes.interface.json";
    default_list::Sample = "../../../../testdata/interface/semantic/default-list.interface.json";
    default_map::Sample = "../../../../testdata/interface/semantic/default-map.interface.json";
    default_struct::Sample = "../../../../testdata/interface/semantic/default-struct.interface.json";
    semantic_empty::Sample = "../../../../testdata/interface/semantic/empty-methods.interface.json";
    mutual_nullable::Sample = "../../../../testdata/interface/semantic/mutual-recursion-through-nullable-reference.interface.json";
    node_list::Sample = "../../../../testdata/interface/semantic/node-recursion-through-list.interface.json";
    optional_nullable::Sample = "../../../../testdata/interface/semantic/optional-and-nullable.interface.json";
    recursion_map::Sample = "../../../../testdata/interface/semantic/recursion-through-map.interface.json";
    recursion_omittable::Sample = "../../../../testdata/interface/semantic/recursion-through-omittable-field.interface.json";
    version_bound::Sample = "../../../../testdata/interface/semantic/version-components-at-bound.interface.json";
    // The `Conformance` interface, three versions.
    conformance_1_1::Conformance = "../../../../conformance/testdata/descriptions/conformance-1.1.0.interface.json";
    conformance_1_2::Conformance = "../../../../conformance/testdata/descriptions/conformance-1.2.0.interface.json";
    conformance_1_3::Conformance = "../../../../conformance/testdata/descriptions/conformance-1.3.0.interface.json";
    // This crate's own descriptions, for what the fixtures do not cover.
    calls::Calls = "generate/calls.interface.json";
    collisions::Edges = "generate/collisions.interface.json";
    defaults::Defaults = "generate/defaults.interface.json";
    depth_mixed::Deep = "generate/depth-mixed.interface.json";
    errors::Failures = "generate/errors.interface.json";
    keywords::Keywords = "generate/keywords.interface.json";
    params::Params = "generate/params.interface.json";
    prelude::Send_ = "generate/prelude.interface.json";
    recursion::Graphs = "generate/recursion.interface.json";
    reserved_types::Self_ = "generate/reserved-types.interface.json";
}

/// The accepted fixtures this SDK refuses to generate, with the compile-fail
/// case that pins the message.
const REFUSED: &[(&str, &str)] = &[
    (
        "../../../../conformance/wire/testdata/canonical/accept/nesting-256.interface.json",
        "trybuild/fail/generate_default_too_deep.rs",
    ),
    (
        "../../../../conformance/wire/testdata/canonical/accept/nesting-type-limit.interface.json",
        "trybuild/fail/generate_type_too_deep.rs",
    ),
];

fn tests_dir() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("tests")
}

/// A path from this file, as the corpus writes it, made comparable.
fn canonical(rel: &str) -> PathBuf {
    fs::canonicalize(tests_dir().join(rel)).unwrap_or_else(|e| panic!("{rel}: {e}"))
}

/// The `*.json` files of `dir` (a path from this file) whose name passes
/// `keep`.
fn files_in(dir: &str, keep: impl Fn(&str) -> bool) -> BTreeSet<PathBuf> {
    fs::read_dir(tests_dir().join(dir))
        .unwrap_or_else(|e| panic!("{dir}: {e}"))
        .map(|entry| entry.unwrap().path())
        .filter(|p| {
            p.is_file()
                && p.extension().is_some_and(|e| e == "json")
                && keep(&p.file_name().unwrap().to_string_lossy())
        })
        .map(|p| fs::canonicalize(p).unwrap())
        .collect()
}

#[test]
fn every_description_of_the_corpus_exports_back_byte_for_byte() {
    let dir = tempfile::tempdir().unwrap();
    let mut same = 0;
    for (rel, export) in CORPUS {
        let committed = fs::read(tests_dir().join(rel)).unwrap_or_else(|e| panic!("{rel}: {e}"));
        let value: Value = serde_json::from_slice(&committed).unwrap();
        let version = value["version"].as_str().unwrap();
        let out = dir.path().join(format!("{same}.interface.json"));
        export(&out, Some(version)).unwrap_or_else(|e| panic!("{rel}: the export failed: {e}"));
        let written = fs::read(&out).unwrap();
        assert!(
            written == committed,
            "{rel}: the export of the generated trait differs from the file\n--- exported\n{}",
            String::from_utf8_lossy(&written)
        );
        same += 1;
    }
    assert_eq!(same, 55, "descriptions generated and exported back byte for byte");
    assert_eq!(CORPUS.len() + REFUSED.len(), 57, "descriptions in the corpus");
}

#[test]
fn every_accepted_fixture_is_generated_or_refused() {
    let generated: BTreeSet<PathBuf> = CORPUS.iter().map(|(rel, _)| canonical(rel)).collect();
    let refused: BTreeSet<PathBuf> = REFUSED.iter().map(|(rel, _)| canonical(rel)).collect();
    assert_eq!(generated.len(), CORPUS.len(), "a description is listed twice");
    assert!(generated.is_disjoint(&refused));
    for (_, case) in REFUSED {
        assert!(tests_dir().join(case).is_file(), "{case}");
    }
    let semantic: Value = serde_json::from_slice(
        &fs::read(tests_dir().join("../../../../testdata/interface/semantic/expect.json")).unwrap(),
    )
    .unwrap();
    let semantic_accept = |name: &str| semantic[name]["verdict"] == "accept";
    let mut accepted = BTreeSet::new();
    accepted.extend(files_in("../../../../conformance/wire/testdata/canonical/accept", |_| true));
    accepted.extend(files_in("../../../../testdata/interface/schema/accept", |_| true));
    accepted.extend(files_in("../../../../testdata/interface/semantic", semantic_accept));
    accepted.extend(files_in("../../../../conformance/testdata/descriptions", |_| true));
    accepted.extend(files_in("generate", |_| true));
    assert_eq!(accepted.len(), 22 + 9 + 13 + 3 + 10);
    for file in &accepted {
        assert!(
            generated.contains(file) || refused.contains(file),
            "{} is neither generated nor refused",
            file.display()
        );
    }
}

// ---------------------------------------------------------------------------
// 2. The Rust names
// ---------------------------------------------------------------------------

/// The value Serde writes for `v`, as a string.
fn wire_value<T: serde::Serialize>(v: &T) -> String {
    serde_json::to_value(v).unwrap().as_str().unwrap().to_string()
}

#[test]
fn a_name_rust_cannot_have_or_that_another_item_has_is_respelled_and_stated() {
    // A type named like the interface, like an item `#[wagon]` adds, or like
    // a name of the prelude ends in `_`, and states its name.
    assert_eq!(<collisions::Edges_ as WireType>::NAME, "Edges");
    assert_eq!(<collisions::EdgesACall_ as WireType>::NAME, "EdgesACall");
    assert_eq!(<collisions::EdgesACallCall_ as WireType>::NAME, "EdgesACallCall");
    assert_eq!(<collisions::EdgesHttpClient_ as WireType>::NAME, "EdgesHttpClient");
    assert_eq!(<collisions::EdgesSendCall_ as WireType>::NAME, "EdgesSendCall");
    for (rust, wire) in [
        (<reserved_types::Self__ as WireType>::NAME, "Self"),
        (<reserved_types::Option_ as WireType>::NAME, "Option"),
        (<reserved_types::Result_ as WireType>::NAME, "Result"),
        (<reserved_types::String_ as WireType>::NAME, "String"),
        (<reserved_types::Vec_ as WireType>::NAME, "Vec"),
        (<reserved_types::Box_ as WireType>::NAME, "Box"),
        (<reserved_types::Some_ as WireType>::NAME, "Some"),
        (<reserved_types::Send_ as WireType>::NAME, "Send"),
        (<reserved_types::HashMap_ as WireType>::NAME, "HashMap"),
        (<reserved_types::BTreeMap_ as WireType>::NAME, "BTreeMap"),
        (<reserved_types::RpcError as WireType>::NAME, "RpcError"),
        (<reserved_types::Bytes as WireType>::NAME, "Bytes"),
        (<reserved_types::Debug as WireType>::NAME, "Debug"),
        (<reserved_types::WireShape as WireType>::NAME, "WireShape"),
        (<prelude::Future_ as WireType>::NAME, "Future"),
        (<prelude::IntoFuture_ as WireType>::NAME, "IntoFuture"),
        (<prelude::Iterator_ as WireType>::NAME, "Iterator"),
        (<prelude::Output as WireType>::NAME, "Output"),
        (<prelude::Pin as WireType>::NAME, "Pin"),
    ] {
        assert_eq!(rust, wire);
    }
    // The interfaces `Self` and `Send` are the traits `Self_` and `Send_`; the
    // type `Self` of the interface `Self` is then `Self__`.
    assert_eq!(caravan_rpc::wagon_metadata("Self").and_then(|m| m.version), Some("3.1.4"));
    assert_eq!(caravan_rpc::wagon_metadata("Send").and_then(|m| m.version), Some("1.0.0"));

    // A type keeps its name and the error enum named like it yields.
    let _: collisions::ChargeError = collisions::ChargeError { code: String::new() };
    let _: collisions::CDError = collisions::CDError {};
    let _ = collisions::ChargeError_::Declined {
        message: String::new(),
        details: collisions::ChargeError { code: "c".into() },
    };
    let _ = collisions::CDError_::Declined {
        message: String::new(),
        details: collisions::ChargeError { code: "c".into() },
    };
    let _ = errors::FirstError {};
    // The catch-all is `Other_` in a file that declares an error `Other`, and
    // the declared error `Self` is the variant `Self_`.
    let first = errors::FirstError_::Self_ {
        message: "m".into(),
        details: errors::Info { reason: "r".into() },
    };
    assert!(matches!(first, errors::FirstError_::Self_ { .. }));
    let _ = errors::FirstError_::Other { message: String::new() };
    let _ = errors::FirstError_::Other_(RpcError::Remote(RpcRemoteError::new("X", "x")));
    let _ = collisions::EdgesError::Other { message: String::new() };
    let _ = calls::FailError::Other(RpcError::Remote(RpcRemoteError::new("X", "x")));

    // An enum's values: letters and digits in PascalCase, `V` in front of
    // what does not start with a letter, `_` until distinct.
    use collisions::Tricky as T;
    let variants = [
        T::V,
        T::V_,
        T::V__,
        T::V___,
        T::V1,
        T::Self_,
        T::V____,
        T::AB,
        T::AB_,
        T::AB__,
        T::Self__,
        T::V_____,
        T::V______,
    ];
    let values: Vec<String> = variants.iter().map(wire_value).collect();
    assert_eq!(
        values,
        ["", "\u{0}", " ", "-", "1", "Self", "V", "a-b", "aB", "a_b", "self", "\u{e9}", "\u{1f600}"]
    );
    assert_eq!(wire_value(&keywords::Kw::Self_), "Self");
    assert_eq!(wire_value(&keywords::Kw::Self__), "self");
    assert_eq!(wire_value(&keywords::Kw::MacroRules), "macro_rules");
    assert_eq!(wire_value(&keywords::Kw::Type), "type");
}

#[test]
fn every_keyword_is_a_member_name() {
    let names = [
        "abstract", "as", "async", "auto", "await", "become", "box", "break", "const",
        "continue", "crate", "default", "do", "dyn", "else", "enum", "extern", "false", "final",
        "fn", "for", "gen", "if", "impl", "in", "let", "loop", "macro", "macro_rules", "match",
        "mod", "move", "mut", "override", "priv", "pub", "raw", "ref", "return", "safe", "self",
        "static", "struct", "super", "trait", "true", "try", "type", "typeof", "union", "unsafe",
        "unsized", "use", "virtual", "where", "while", "yield",
    ];
    let mut object = serde_json::Map::new();
    for (i, name) in names.iter().enumerate() {
        let value = if *name == "type" { json!("self") } else { json!(i % 2 == 0) };
        object.insert(name.to_string(), value);
    }
    let object = Value::Object(object);
    // The struct `Keywords` of the interface `Keywords` is `Keywords_`.
    let decoded: keywords::Keywords_ = serde_json::from_value(object.clone()).unwrap();
    assert_eq!(serde_json::to_value(&decoded).unwrap(), object);
    // `self`, `super` and `crate` are spelled with `_`; the others are raw.
    assert!(decoded.r#abstract && decoded.crate_ && decoded.self_ && decoded.r#yield);
    assert!(!decoded.super_ && !decoded.r#gen && !decoded.r#as);
    assert_eq!(decoded.r#type, keywords::Kw::Self__);
}

#[test]
fn an_omittable_field_that_is_none_is_left_off_the_wire() {
    let value = calls::Presence {
        nested: Some(Box::new(calls::Presence {
            nested: None,
            opt: Some("o".into()),
            req: "inner".into(),
            req_null: Some("n".into()),
        })),
        opt: None,
        req: "outer".into(),
        req_null: None,
    };
    assert_eq!(
        caravan_rpc::codec::to_wire_value(&value).unwrap(),
        json!({
            "nested": {"opt": "o", "req": "inner", "req_null": "n"},
            "req": "outer",
            "req_null": null,
        })
    );
    // Absent and `null` read the same; a required field that may be null
    // must be present.
    let read = |text: &str| caravan_rpc::codec::from_wire_str::<calls::Presence>(text);
    let absent = read(r#"{"req": "r", "req_null": null}"#).unwrap();
    let null = read(r#"{"req": "r", "req_null": null, "opt": null, "nested": null}"#).unwrap();
    assert_eq!(absent, null);
    assert!(absent.opt.is_none() && absent.nested.is_none());
}

#[test]
fn recursion_is_boxed_only_where_a_value_would_contain_itself() {
    // `Node.parent` and `Tree.next` refer back to their own struct through a
    // nullable reference, and so do `B.c` (B, C, A, B) and `P.q` and `Q.p`:
    // each is boxed. Lists and maps hold their elements on the heap already.
    let node = recursion::Node {
        children: vec![recursion::Node { children: Vec::new(), parent: None }],
        parent: Some(Box::new(recursion::Node { children: Vec::new(), parent: None })),
    };
    let a = recursion::A {
        b: recursion::B {
            c: Some(Box::new(recursion::C {
                a: recursion::A { b: recursion::B { c: None } },
            })),
        },
    };
    let p = recursion::P {
        q: Some(Box::new(recursion::Q { p: Some(Box::new(recursion::P { q: None })) })),
    };
    let tree = recursion::Tree {
        kids: [("k".to_string(), recursion::Tree { kids: Default::default(), next: None })]
            .into_iter()
            .collect(),
        next: Some(Box::new(recursion::Tree { kids: Default::default(), next: None })),
    };
    let x = recursion::X { ys: vec![recursion::Y { xs: Vec::new() }] };
    let _ = (node, a, p, tree, x);
}

// ---------------------------------------------------------------------------
// The crate of processes: its sources
// ---------------------------------------------------------------------------

/// Serving with every request captured, shared by the providers: the port is
/// printed as `port <n>`, then each request as `call <path> <body>`, until
/// standard input closes.
const SERVE_RS: &str = r#"use std::io::BufRead;

use axum::body::Body;
use axum::extract::Request;
use axum::middleware::Next;

async fn capture(request: Request, next: Next) -> axum::response::Response {
    let (parts, body) = request.into_parts();
    let bytes = axum::body::to_bytes(body, 1 << 20).await.expect("a body");
    println!("call {} {}", parts.uri.path(), String::from_utf8_lossy(&bytes));
    next.run(Request::from_parts(parts, Body::from(bytes))).await
}

pub fn serve(mounted: caravan_rpc::mount::Mounted) {
    let runtime = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .expect("a runtime");
    runtime.block_on(async move {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.expect("bind");
        println!("port {}", listener.local_addr().expect("an address").port());
        let app = mounted.routes::<()>().layer(axum::middleware::from_fn(capture));
        tokio::spawn(async move { axum::serve(listener, app).await.expect("serve") });
        tokio::task::spawn_blocking(|| {
            let mut sink = String::new();
            let stdin = std::io::stdin();
            while stdin.lock().read_line(&mut sink).unwrap_or(0) > 0 {}
        })
        .await
        .expect("stdin");
    });
}
"#;

/// The hand-written provider: the trait of the shared reserved-names
/// description written by hand, `self` given its wire name with
/// `#[wire(name = "self")]`, beside `self_` and `from_`, which keep theirs.
const NAMES_PROVIDER_RS: &str = r#"use std::sync::Arc;

use caravan_rpc::{RpcError, provide, wagon};

#[path = "../serve.rs"]
mod serve;

#[wagon(description = "reserved-names.interface.json")]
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

fn main() {
    provide::<dyn Names>(Arc::new(Provider));
    let mounted = caravan_rpc::mount::Mount::new()
        .interface::<dyn Names>()
        .build()
        .expect("the serving checks pass");
    serve::serve(mounted);
}
"#;

/// The generated side: a provider of `Calls`, a caller of `Calls` and a
/// caller of the reserved-names fixture, all from generated code. Its first
/// argument picks the role; a caller takes the provider's address second.
const GENERATED_RS: &str = r##"use std::sync::Arc;

use caravan_rpc::__macro_support::async_trait::async_trait;
use caravan_rpc::__macro_support::serde_json::json;
use caravan_rpc::{Bytes, ClientOptions, RpcError, RpcRemoteError, client_with};

#[path = "../serve.rs"]
mod serve;

mod calls {
    caravan_rpc::include_interface!("calls.interface.json");
}

mod names {
    caravan_rpc::include_interface!("reserved-names.interface.json");
}

struct CallsProvider;

#[async_trait]
impl calls::Calls for CallsProvider {
    async fn bytes(&self, data: Bytes) -> Result<Bytes, RpcError> {
        let mut reversed = data.into_vec();
        reversed.reverse();
        Ok(Bytes::from(reversed))
    }

    async fn defaults(
        &self,
        text: String,
        count: i64,
        label: Option<String>,
        mode: calls::Mode,
        filter: calls::Filter,
        blob: Bytes,
        tags: Vec<String>,
        after: String,
    ) -> Result<String, RpcError> {
        Ok(format!(
            "{text} {count} {label:?} {mode:?} {} {:?} {:?} {tags:?} {after}",
            filter.limit,
            filter.author,
            blob.as_ref()
        ))
    }

    async fn echo(&self, value: calls::Presence) -> Result<calls::Presence, RpcError> {
        Ok(value)
    }

    async fn fail(&self, code: String) -> Result<String, calls::FailError> {
        match code.as_str() {
            "Declined" => Err(calls::FailError::Declined {
                message: "card declined".into(),
                details: calls::Reason { field: "card".into(), retryable: true },
            }),
            "Plain" => Err(calls::FailError::Plain { message: "plainly not".into() }),
            "PlainWithDetails" => Err(calls::FailError::Other(RpcError::Remote(
                RpcRemoteError::with_details("Plain", "with details", json!({"x": 1})),
            ))),
            "DeclinedWithout" => Err(calls::FailError::Other(RpcError::Remote(
                RpcRemoteError::new("Declined", "no details"),
            ))),
            "Mystery" => Err(calls::FailError::Other(RpcError::Remote(
                RpcRemoteError::with_details("Mystery", "who knows", json!({"k": [1]})),
            ))),
            _ => Ok(code),
        }
    }

    async fn ping(&self) -> Result<(), RpcError> {
        Ok(())
    }
}

fn provide_calls() {
    caravan_rpc::provide::<dyn calls::Calls>(Arc::new(CallsProvider));
    let mounted = caravan_rpc::mount::Mount::new()
        .interface::<dyn calls::Calls>()
        .build()
        .expect("the serving checks pass");
    serve::serve(mounted);
}

async fn call_calls(url: &str) {
    let api = client_with::<dyn calls::Calls>(ClientOptions::new().url(url)).unwrap();

    // Arguments and results, every argument sent.
    api.ping().await.unwrap();
    let back = api.bytes(Bytes::from(vec![1, 2, 3])).await.unwrap();
    assert_eq!(back.as_ref(), &[3, 2, 1]);
    let text = api
        .defaults(
            "t".into(),
            3,
            Some("l".into()),
            calls::Mode::Fast,
            calls::Filter { author: Some("a".into()), limit: 1 },
            Bytes::from(vec![0]),
            vec![],
            "z".into(),
        )
        .await
        .unwrap();
    assert_eq!(text, r#"t 3 Some("l") Fast 1 Some("a") [0] [] z"#);

    // The three presence states, there and back.
    let value = calls::Presence {
        nested: Some(Box::new(calls::Presence {
            nested: None,
            opt: Some("o".into()),
            req: "inner".into(),
            req_null: Some("n".into()),
        })),
        opt: None,
        req: "outer".into(),
        req_null: None,
    };
    assert_eq!(api.echo(value.clone()).await.unwrap(), value);

    // Defaults left out: the call builder sends only what is set.
    let wire = client_with::<calls::CallsHttpClient>(ClientOptions::new().url(url)).unwrap();
    let text = wire.defaults_call("t".into(), "z".into()).send().await.unwrap();
    assert_eq!(text, r#"t 7 None Safe 10 None [65] ["a", "b"] z"#);
    let text = wire
        .defaults_call("t".into(), "z".into())
        .count(4)
        .mode(calls::Mode::Fast)
        .send()
        .await
        .unwrap();
    assert_eq!(text, r#"t 4 None Fast 10 None [65] ["a", "b"] z"#);

    // Declared errors: with details, without, and what falls through.
    match api.fail("Declined".into()).await {
        Err(calls::FailError::Declined { message, details }) => {
            assert_eq!(message, "card declined");
            assert_eq!(details, calls::Reason { field: "card".into(), retryable: true });
        }
        other => panic!("expected Declined, got {other:?}"),
    }
    match api.fail("Plain".into()).await {
        Err(calls::FailError::Plain { message }) => assert_eq!(message, "plainly not"),
        other => panic!("expected Plain, got {other:?}"),
    }
    for (code, wire_code, message, details) in [
        ("Mystery", "Mystery", "who knows", Some(json!({"k": [1]}))),
        ("PlainWithDetails", "Plain", "with details", Some(json!({"x": 1}))),
        ("DeclinedWithout", "Declined", "no details", None),
    ] {
        match api.fail(code.into()).await {
            Err(calls::FailError::Other(RpcError::Remote(remote))) => {
                assert_eq!(remote.code, wire_code, "{code}");
                assert_eq!(remote.message, message, "{code}");
                assert_eq!(remote.details, details, "{code}");
            }
            other => panic!("{code}: expected the catch-all, got {other:?}"),
        }
    }
    assert_eq!(api.fail("fine".into()).await.unwrap(), "fine");
}

async fn call_names(url: &str) {
    let names = client_with::<dyn names::Names>(ClientOptions::new().url(url)).unwrap();
    assert_eq!(names.self_().await.unwrap(), "self");
    assert_eq!(names.call("a".into(), true).await.unwrap(), "call a true");
    assert_eq!(names.put(7, "b".into()).await.unwrap(), "put 7 b");
    assert_eq!(names.r#move("x".into(), "y".into()).await.unwrap(), "move x y");
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let runtime = || {
        tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("a runtime")
    };
    match args.get(1).map(String::as_str) {
        Some("provide-calls") => provide_calls(),
        Some("call-calls") => runtime().block_on(call_calls(&args[2])),
        Some("call-names") => runtime().block_on(call_names(&args[2])),
        other => panic!("no role {other:?}"),
    }
    println!("passed");
}
"##;

/// Build the crate of processes, against this workspace's SDK and the
/// versions its lock file resolved, once; its `target/debug` directory.
fn processes() -> &'static Path {
    static BUILT: OnceLock<PathBuf> = OnceLock::new();
    BUILT.get_or_init(|| {
        let dir = Path::new(env!("CARGO_TARGET_TMPDIR")).join("generate-processes");
        let bin = dir.join("src").join("bin");
        fs::create_dir_all(&bin).unwrap();
        let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
        let manifest = format!(
            "[package]\nname = \"generate-processes\"\nversion = \"0.0.0\"\nedition = \"2024\"\npublish = false\n\n[workspace]\n\n[dependencies]\ncaravan-rpc = {{ path = '{}' }}\naxum = \"0.8\"\ntokio = {{ version = \"1\", features = [\"rt-multi-thread\", \"net\"] }}\n",
            caravan.display()
        );
        write_if_changed(&dir.join("Cargo.toml"), manifest.as_bytes());
        let lock = caravan.join("../Cargo.lock");
        if lock.exists() && !dir.join("Cargo.lock").exists() {
            fs::copy(&lock, dir.join("Cargo.lock")).unwrap();
        }
        write_if_changed(&dir.join("src").join("serve.rs"), SERVE_RS.as_bytes());
        write_if_changed(&bin.join("names-provider.rs"), NAMES_PROVIDER_RS.as_bytes());
        write_if_changed(&bin.join("generated.rs"), GENERATED_RS.as_bytes());
        for (name, rel) in [
            (
                "reserved-names.interface.json",
                "../../../../conformance/wire/testdata/canonical/accept/reserved-names.interface.json",
            ),
            ("calls.interface.json", "generate/calls.interface.json"),
        ] {
            write_if_changed(&bin.join(name), &fs::read(tests_dir().join(rel)).unwrap());
        }
        let target = dir.join("target");
        let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
        let out = Command::new(cargo)
            .args(["build", "--bins", "--manifest-path"])
            .arg(dir.join("Cargo.toml"))
            .env("CARGO_TARGET_DIR", &target)
            .env("CARGO_TERM_COLOR", "never")
            .env_remove("CARAVAN_EXPORT")
            .output()
            .expect("cargo runs");
        assert!(
            out.status.success(),
            "the crate of processes does not build:\n{}",
            String::from_utf8_lossy(&out.stderr)
        );
        target.join("debug")
    })
}

/// Write `bytes` to `path` unless it holds them already, so that a build
/// that is up to date stays so.
fn write_if_changed(path: &Path, bytes: &[u8]) {
    if fs::read(path).is_ok_and(|current| current == bytes) {
        return;
    }
    fs::write(path, bytes).unwrap();
}

/// A binary of the crate of processes, with no authentication.
fn process(name: &str) -> Command {
    let mut path = processes().join(name);
    if cfg!(windows) {
        path.set_extension("exe");
    }
    let mut command = Command::new(path);
    command
        .env("CARAVAN_RPC_AUTH", "none")
        .env_remove("CARAVAN_EXPORT");
    command
}

/// A provider process: it prints `port <n>`, then `call <path> <body>` for
/// each request, and serves until its standard input closes.
struct Provider {
    child: Child,
    lines: BufReader<ChildStdout>,
    url: String,
}

impl Provider {
    fn start(mut command: Command) -> Provider {
        let mut child = command
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit())
            .spawn()
            .expect("start the provider");
        let mut lines = BufReader::new(child.stdout.take().unwrap());
        let mut line = String::new();
        let port = loop {
            line.clear();
            if lines.read_line(&mut line).unwrap() == 0 {
                let status = child.wait();
                panic!("the provider ended before it listened: {status:?}");
            }
            if let Some(port) = line.trim().strip_prefix("port ") {
                break port.to_string();
            }
        };
        Provider {
            child,
            lines,
            url: format!("http://127.0.0.1:{port}"),
        }
    }

    /// Run the generated caller in `role` against this provider and require
    /// it to pass.
    fn answer(&self, role: &str) {
        let out = process("generated")
            .args([role, &self.url])
            .stdin(Stdio::null())
            .output()
            .expect("run the caller");
        assert!(
            out.status.success() && String::from_utf8_lossy(&out.stdout).contains("passed"),
            "the caller {role} failed: {}\n--- stdout\n{}\n--- stderr\n{}",
            out.status,
            String::from_utf8_lossy(&out.stdout),
            String::from_utf8_lossy(&out.stderr)
        );
    }

    /// Stop the provider; the requests it captured, each `(path, body)`.
    fn stop(mut self) -> Vec<(String, Value)> {
        drop(self.child.stdin.take());
        let _ = self.child.wait();
        let mut calls = Vec::new();
        let mut line = String::new();
        while self.lines.read_line(&mut line).unwrap() > 0 {
            if let Some(rest) = line.trim_end().strip_prefix("call ") {
                let (path, body) = rest.split_once(' ').expect("a path and a body");
                calls.push((path.to_string(), serde_json::from_str(body).expect("a JSON body")));
            }
            line.clear();
        }
        calls
    }
}

// ---------------------------------------------------------------------------
// 3. Calls through generated code
// ---------------------------------------------------------------------------

#[test]
fn calls_through_generated_code() {
    let mut command = process("generated");
    command.arg("provide-calls");
    let provider = Provider::start(command);
    provider.answer("call-calls");

    // A raw call: an omittable field sent as `null` is accepted, and a
    // required field that may be null cannot be left out.
    let raw = |args: Value| {
        let response = reqwest::blocking::Client::new()
            .post(format!("{}/_caravan/rpc/Calls/echo", provider.url))
            .header("Content-Type", "application/json")
            .header("X-Caravan-Rpc-Version", "2")
            .header("X-Caravan-Rpc-Interface", "Calls@1.0.0")
            .body(json!({ "args": args }).to_string())
            .send()
            .unwrap();
        let status = response.status().as_u16();
        (status, serde_json::from_str::<Value>(&response.text().unwrap()).unwrap())
    };
    let (status, body) = raw(json!({"value": {"req": "r", "req_null": null, "opt": null}}));
    assert_eq!(
        (status, &body["result"]),
        (200, &json!({"req": "r", "req_null": null})),
        "{body}"
    );
    let (status, body) = raw(json!({"value": {"req": "r"}}));
    assert_eq!(status, 400, "{body}");
    assert_eq!(body["error"]["code"], "bad-argument", "{body}");

    let calls = provider.stop();
    let args = |method: &str| -> Vec<Value> {
        calls
            .iter()
            .filter(|(path, _)| path == &format!("/_caravan/rpc/Calls/{method}"))
            .map(|(_, body)| body["args"].clone())
            .collect()
    };
    // Every argument the trait method takes is sent; the call builder sends
    // only the required ones and those set, and the provider applies the
    // file's defaults to the rest.
    let defaults = args("defaults");
    assert_eq!(defaults.len(), 3, "{calls:?}");
    assert_eq!(
        defaults[0],
        json!({
            "text": "t", "count": 3, "label": "l", "mode": "fast",
            "filter": {"author": "a", "limit": 1}, "blob": "AA==", "tags": [], "after": "z",
        })
    );
    assert_eq!(defaults[1], json!({"text": "t", "after": "z"}));
    assert_eq!(defaults[2], json!({"text": "t", "after": "z", "count": 4, "mode": "fast"}));
    // The omittable field that is `None` is absent; the required one that is
    // `None` is `null`.
    assert_eq!(
        args("echo")[0],
        json!({"value": {
            "nested": {"opt": "o", "req": "inner", "req_null": "n"},
            "req": "outer",
            "req_null": null,
        }})
    );
    assert_eq!(args("fail").len(), 6);
}

// ---------------------------------------------------------------------------
// 4. A hand-written provider of the reserved-names fixture
// ---------------------------------------------------------------------------

#[test]
fn a_hand_written_provider_of_reserved_names_answers_a_generated_caller() {
    let provider = Provider::start(process("names-provider"));
    provider.answer("call-names");
    let calls = provider.stop();
    // `self` and `self_` are two names on the wire, each its own: the method
    // `self` and the parameter `self` of `call`, beside the parameter `self_`
    // of `put`.
    assert_eq!(
        calls,
        vec![
            ("/_caravan/rpc/Names/self".to_string(), json!({"args": {}})),
            (
                "/_caravan/rpc/Names/call".to_string(),
                json!({"args": {"self": "a", "cls": true}})
            ),
            (
                "/_caravan/rpc/Names/put".to_string(),
                json!({"args": {"self_": 7, "from_": "b"}})
            ),
            (
                "/_caravan/rpc/Names/move".to_string(),
                json!({"args": {"from": "x", "to": "y"}})
            ),
        ]
    );
}
