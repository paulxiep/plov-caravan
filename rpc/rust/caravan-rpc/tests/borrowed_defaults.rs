//! A described wagon's borrowed parameter takes every default an owned one
//! does.
//!
//! The provider of a described wagon builds a borrowed parameter's default as
//! a value of the owned type, decoded from the JSON value the file records,
//! and lends it to the method exactly as it lends a supplied argument. Every
//! borrowed form the SDK accepts (`&str`, `&[u8]`, `&[T]`, `&[&str]`,
//! `&[&[u8]]`, `Option<&str>`, `Option<&[u8]>`, and `&T` for a struct, an
//! enum, an integer, a float, a `String`, a `Vec`, a `HashMap`, a `BTreeMap`,
//! an `Option`, a `Box` and `caravan_rpc::Bytes`) with every default form
//! that makes sense for it (each literal form of the README, `None`/`Some`,
//! the JSON form; `tests/borrowed/rows.rs`), with the argument supplied
//! (through the call builder's setter, which takes the borrowed type) and
//! left out: the method receives the right value. The export of the
//! described wagon is its description, which states the defaults the calls
//! return; `borrowed_defaults_owned.rs` builds the same rows with owned
//! parameters and JSON defaults against the same description, and exports it
//! too.
//!
//! A wagon without a description evaluates `#[default = …]` as written, at
//! the borrowed type, and decodes `#[default(json = …)]`: it takes the rows
//! whose form is a value of the borrowed type in Rust, and every JSON row
//! (`bare_rows!`).

#![cfg(all(feature = "client", feature = "server"))]

mod borrowed;
mod exported;

use std::collections::{BTreeMap, HashMap};
use std::path::Path;
use std::sync::{Arc, OnceLock};

use borrowed::{Filter, Provider, Shade, expected, got};
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::Value;

macro_rules! rows {
    ($(
        $m:ident $c:ident [$($attr:tt)*] [$($b:tt)*] [$($o:tt)*] $json:literal
        ($own:expr) ($sup:expr) $sup_json:literal;
    )*) => {
        /// The borrowed forms, described.
        #[wagon(description = "matrix/borrowed.interface.json")]
        pub trait Borrowed: Send + Sync {
            $( fn $m(&self, #[$($attr)*] p: $($b)*) -> Result<$($o)*, RpcError>; )*
        }

        impl Borrowed for Provider {
            $( fn $m(&self, p: $($b)*) -> Result<$($o)*, RpcError> { Ok(($own)(p)) } )*
        }

        /// Each cell: `(where, what the call returned, what it should have)`.
        fn calls(url: &str) -> Vec<(String, Value, Value)> {
            let options = || ClientOptions::new().url(url);
            let described = client_with::<BorrowedHttpClient>(options()).expect("the client");
            let mut out = Vec::new();
            $(
                let (m, owned) = (stringify!($m), stringify!($($o)*));
                out.push((format!("{m}, described, left out"), got(described.$c().send()), expected($json, owned)));
                out.push((format!("{m}, described, supplied"), got(described.$c().p($sup).send()), expected($sup_json, owned)));
            )*
            out
        }

        /// The number of rows.
        const ROWS: usize = [$(stringify!($m)),*].len();
    };
}

include!("borrowed/rows.rs");

/// The rows of `borrowed/rows.rs` a wagon without a description builds: a
/// form that is a value of the borrowed type in Rust, and every JSON form.
macro_rules! bare_rows {
    ($(
        $m:ident $c:ident [$($attr:tt)*] [$($b:tt)*] [$($o:tt)*] $json:literal
        ($own:expr) ($sup:expr) $sup_json:literal;
    )*) => {
        /// The borrowed forms, without a description.
        #[wagon]
        pub trait BareBorrowed: Send + Sync {
            $( fn $m(&self, #[$($attr)*] p: $($b)*) -> Result<$($o)*, RpcError>; )*
        }

        impl BareBorrowed for Provider {
            $( fn $m(&self, p: $($b)*) -> Result<$($o)*, RpcError> { Ok(($own)(p)) } )*
        }

        fn bare_calls(url: &str) -> Vec<(String, Value, Value)> {
            let bare = client_with::<BareBorrowedHttpClient>(ClientOptions::new().url(url)).expect("the client");
            let mut out = Vec::new();
            $(
                let (m, owned) = (stringify!($m), stringify!($($o)*));
                out.push((format!("{m}, bare, left out"), got(bare.$c().send()), expected($json, owned)));
                out.push((format!("{m}, bare, supplied"), got(bare.$c().p($sup).send()), expected($sup_json, owned)));
            )*
            out
        }

        const BARE_ROWS: usize = [$(stringify!($m)),*].len();
    };
}

bare_rows! {
    s_lit s_lit_call [default = "x"] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_into s_into_call [default = "x".into()] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_json s_json_call [default(json = "\"x\"")] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    b_ref b_ref_call [default = &[72, 105]] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_empty b_empty_call [default = &[]] [&[u8]] [Vec<u8>] "\"\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_json b_json_call [default(json = "\"SGk=\"")] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    l_ref l_ref_call [default = &[1, 2]] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_empty l_empty_call [default = &[]] [&[i64]] [Vec<i64>] "[]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_json l_json_call [default(json = "[1,2]")] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_struct l_struct_call [default(json = "[{\"active\":true}]")] [&[Filter]] [Vec<Filter>] "[{\"active\":true}]"
        (|p: &[Filter]| p.to_vec()) (&[Filter { active: false }]) "[{\"active\":false}]";
    l_float l_float_call [default = &[0.5, 1e21]] [&[f64]] [Vec<f64>] "[0.5,1e21]"
        (|p: &[f64]| p.to_vec()) (&[2.5f64]) "[2.5]";
    ss_ref ss_ref_call [default = &["a", "b"]] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    ss_json ss_json_call [default(json = "[\"a\",\"b\"]")] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    bb_ref bb_ref_call [default = &[&[72, 105], &[]]] [&[&[u8]]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]"
        (|p: &[&[u8]]| p.iter().map(|b| b.to_vec()).collect::<Vec<_>>()) (&[&[1u8, 2][..]]) "[\"AQI=\"]";
    bb_json bb_json_call [default(json = "[\"SGk=\",\"\"]")] [&[&[u8]]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]"
        (|p: &[&[u8]]| p.iter().map(|b| b.to_vec()).collect::<Vec<_>>()) (&[&[1u8, 2][..]]) "[\"AQI=\"]";
    os_none os_none_call [default = None] [Option<&str>] [Option<String>] "null"
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    os_some os_some_call [default = Some("x")] [Option<&str>] [Option<String>] "\"x\""
        (|p: Option<&str>| p.map(str::to_string)) (None) "null";
    os_json os_json_call [default(json = "\"x\"")] [Option<&str>] [Option<String>] "\"x\""
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    os_null os_null_call [default(json = "null")] [Option<&str>] [Option<String>] "null"
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    ob_none ob_none_call [default = None] [Option<&[u8]>] [Option<Vec<u8>>] "null"
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (Some(&[1u8, 2][..])) "\"AQI=\"";
    ob_some ob_some_call [default = Some(&[72, 105])] [Option<&[u8]>] [Option<Vec<u8>>] "\"SGk=\""
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (None) "null";
    ob_json ob_json_call [default(json = "\"SGk=\"")] [Option<&[u8]>] [Option<Vec<u8>>] "\"SGk=\""
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (Some(&[1u8, 2][..])) "\"AQI=\"";
    r_struct r_struct_call [default(json = "{\"active\":true}")] [&Filter] [Filter] "{\"active\":true}"
        (|p: &Filter| p.clone()) (&Filter { active: false }) "{\"active\":false}";
    r_enum r_enum_call [default(json = "\"light\"")] [&Shade] [Shade] "\"light\""
        (|p: &Shade| *p) (&Shade::DarkGray) "\"dark_gray\"";
    r_int_json r_int_json_call [default(json = "3")] [&i64] [i64] "3"
        (|p: &i64| *p) (&7i64) "7";
    r_float r_float_call [default(json = "1.50")] [&f64] [f64] "1.5"
        (|p: &f64| *p) (&2.5f64) "2.5";
    r_vec_json r_vec_json_call [default(json = "[1,2]")] [&Vec<i64>] [Vec<i64>] "[1,2]"
        (|p: &Vec<i64>| p.clone()) (&vec![7i64]) "[7]";
    r_hash r_hash_call [default(json = "{\"k\":1}")] [&HashMap<String, i64>] [HashMap<String, i64>] "{\"k\":1}"
        (|p: &HashMap<String, i64>| p.clone()) (&HashMap::from([(String::from("j"), 7i64)])) "{\"j\":7}";
    r_tree r_tree_call [default(json = "{\"k\":1}")] [&BTreeMap<String, i64>] [BTreeMap<String, i64>] "{\"k\":1}"
        (|p: &BTreeMap<String, i64>| p.clone()) (&BTreeMap::from([(String::from("j"), 7i64)])) "{\"j\":7}";
    r_box r_box_call [default(json = "3")] [&Box<i64>] [Box<i64>] "3"
        (|p: &Box<i64>| p.clone()) (&Box::new(7i64)) "7";
    r_bytes_json r_bytes_json_call [default(json = "\"SGk=\"")] [&Bytes] [Bytes] "\"SGk=\""
        (|p: &Bytes| p.clone()) (&Bytes(vec![1, 2])) "\"AQI=\"";
}

/// Borrowed types a `macro_rules!` macro passes as `$t:ty`, which reach the
/// attribute inside an invisible group.
macro_rules! through_ty {
    ($s:ty, $b:ty) => {
        #[wagon]
        pub trait ThroughTy: Send + Sync {
            fn s(&self, #[default = "x"] p: $s) -> Result<String, RpcError>;
            fn b(&self, #[default = &[72, 105]] p: $b) -> Result<Vec<u8>, RpcError>;
        }
    };
}

through_ty!(&str, &[u8]);

impl ThroughTy for Provider {
    fn s(&self, p: &str) -> Result<String, RpcError> {
        Ok(p.to_string())
    }
    fn b(&self, p: &[u8]) -> Result<Vec<u8>, RpcError> {
        Ok(p.to_vec())
    }
}

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn Borrowed>(Arc::new(Provider));
        provide::<dyn BareBorrowed>(Arc::new(Provider));
        provide::<dyn ThroughTy>(Arc::new(Provider));
        borrowed::serve(
            Mount::new()
                .interface::<dyn Borrowed>()
                .interface::<dyn BareBorrowed>()
                .interface::<dyn ThroughTy>(),
        )
    })
}

#[test]
fn a_borrowed_type_passed_through_a_macro_is_a_borrowed_parameter() {
    let client = client_with::<ThroughTyHttpClient>(ClientOptions::new().url(base())).expect("the client");
    assert_eq!(client.s_call().send().unwrap(), "x");
    assert_eq!(client.s_call().p("yz").send().unwrap(), "yz");
    assert_eq!(client.b_call().send().unwrap(), b"Hi".to_vec());
    assert_eq!(client.b_call().p(&[1, 2]).send().unwrap(), vec![1, 2]);
}

#[test]
fn every_borrowed_form_takes_every_default_form() {
    let mut calls = calls(base());
    calls.extend(bare_calls(base()));
    let faults: Vec<String> = calls
        .iter()
        .filter(|(_, got, want)| got != want)
        .map(|(cell, got, want)| format!("{cell}: got {got}, want {want}"))
        .collect();
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!((ROWS, BARE_ROWS), (55, 31));
    assert_eq!(calls.len(), (ROWS + BARE_ROWS) * 2);
}

#[test]
fn the_export_is_the_description() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("borrowed.interface.json");
    exported::export_to::<dyn Borrowed>(&path, Some("1.0.0")).expect("the export");
    let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/matrix/borrowed.interface.json");
    assert!(std::fs::read(&path).unwrap() == std::fs::read(file).unwrap());
}
