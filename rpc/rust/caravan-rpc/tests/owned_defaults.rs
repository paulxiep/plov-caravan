//! Every default form the README lists works for every parameter type it
//! fits, owned as well as borrowed (`borrowed_defaults.rs`).
//!
//! A described wagon's provider applies the JSON value its build read, the
//! value the file records, decoded at the parameter's owned type and then
//! borrowed or boxed as the signature needs: so `"x"` is a `String` default,
//! `[1, 2]` and `&[1, 2]` are `Vec<i64>` defaults, `5` is a `Box<i64>`
//! default and `b"Hi"` and `vec![72, 105]` are bytes at any depth. A wagon
//! without a description evaluates its `#[default = …]` tokens as written,
//! so it takes only the rows whose form is a value of the parameter's type
//! in Rust (`bare`), and every JSON form. Each row is called with the
//! argument supplied and left out, and the described wagon's export is its
//! description.

#![cfg(all(feature = "client", feature = "server"))]

mod borrowed;
mod exported;

use std::collections::{BTreeMap, HashMap};
use std::path::Path;
use std::sync::{Arc, OnceLock};

use borrowed::{Provider, expected, got};
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::Value;

macro_rules! rows {
    (
        described: [$(
            $m:ident $c:ident [$($attr:tt)*] [$($t:tt)*] $json:literal ($sup:expr) $sup_json:literal;
        )*]
        bare: [$(
            $bm:ident $bc:ident [$($battr:tt)*] [$($bt:tt)*] $bjson:literal ($bsup:expr) $bsup_json:literal;
        )*]
    ) => {
        /// The owned forms, described.
        #[wagon(description = "matrix/owned-forms.interface.json")]
        pub trait Owned: Send + Sync {
            $( fn $m(&self, #[$($attr)*] p: $($t)*) -> Result<$($t)*, RpcError>; )*
        }

        /// The owned forms a wagon without a description builds.
        #[wagon]
        pub trait BareOwned: Send + Sync {
            $( fn $bm(&self, #[$($battr)*] p: $($bt)*) -> Result<$($bt)*, RpcError>; )*
        }

        impl Owned for Provider {
            $( fn $m(&self, p: $($t)*) -> Result<$($t)*, RpcError> { Ok(p) } )*
        }

        impl BareOwned for Provider {
            $( fn $bm(&self, p: $($bt)*) -> Result<$($bt)*, RpcError> { Ok(p) } )*
        }

        /// Each cell: `(where, what the call returned, what it should have)`.
        fn calls(url: &str) -> Vec<(String, Value, Value)> {
            let options = || ClientOptions::new().url(url);
            let described = client_with::<OwnedHttpClient>(options()).expect("the client");
            let bare = client_with::<BareOwnedHttpClient>(options()).expect("the client");
            let mut out = Vec::new();
            $(
                let (m, owned) = (stringify!($m), stringify!($($t)*));
                out.push((format!("{m}, described, left out"), got(described.$c().send()), expected($json, owned)));
                out.push((format!("{m}, described, supplied"), got(described.$c().p($sup).send()), expected($sup_json, owned)));
            )*
            $(
                let (m, owned) = (stringify!($bm), stringify!($($bt)*));
                out.push((format!("{m}, bare, left out"), got(bare.$bc().send()), expected($bjson, owned)));
                out.push((format!("{m}, bare, supplied"), got(bare.$bc().p($bsup).send()), expected($bsup_json, owned)));
            )*
            out
        }
    };
}

rows! {
    described: [
    o_string_lit o_string_lit_call [default = "x"] [String] "\"x\"" (String::from("y")) "\"y\"";
    o_opt_string_lit o_opt_string_lit_call [default = Some("x")] [Option<String>] "\"x\"" (None) "null";
    o_vec_array o_vec_array_call [default = [1, 2]] [Vec<i64>] "[1,2]" (vec![7]) "[7]";
    o_vec_ref o_vec_ref_call [default = &[1, 2]] [Vec<i64>] "[1,2]" (vec![7]) "[7]";
    o_vec_opt o_vec_opt_call [default = [Some("a"), None]] [Vec<Option<String>>] "[\"a\",null]" (vec![None]) "[null]";
    o_vec_strs o_vec_strs_call [default = vec!["a", "b"]] [Vec<String>] "[\"a\",\"b\"]" (vec![]) "[]";
    o_vecu8_bstr o_vecu8_bstr_call [default = b"Hi"] [Vec<u8>] "\"SGk=\"" (vec![1, 2]) "\"AQI=\"";
    o_vecu8_ref o_vecu8_ref_call [default = &[72, 105]] [Vec<u8>] "\"SGk=\"" (vec![1, 2]) "\"AQI=\"";
    o_vecvec o_vecvec_call [default = vec![vec![72, 105], Vec::new()]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]" (vec![vec![1, 2]]) "[\"AQI=\"]";
    o_vecvec_bstr o_vecvec_bstr_call [default = [b"Hi"]] [Vec<Vec<u8>>] "[\"SGk=\"]" (vec![]) "[]";
    o_opt_vecu8 o_opt_vecu8_call [default = Some(vec![72, 105])] [Option<Vec<u8>>] "\"SGk=\"" (None) "null";
    o_bytes_bstr o_bytes_bstr_call [default = b"Hi"] [Bytes] "\"SGk=\"" (Bytes(vec![1, 2])) "\"AQI=\"";
    o_bytes_vec o_bytes_vec_call [default = vec![72, 105]] [Bytes] "\"SGk=\"" (Bytes(vec![1, 2])) "\"AQI=\"";
    o_f32 o_f32_call [default = 0.5] [f32] "0.5" (2.5f32) "2.5";
    o_f64_exp o_f64_exp_call [default = 1e2] [f64] "100.0" (2.5) "2.5";
    o_f64_int o_f64_int_call [default(json = "10000000000000000")] [f64] "1e16" (2.5) "2.5";
    o_map_new o_map_new_call [default = std::collections::HashMap::new()] [HashMap<String, i64>] "{}" (HashMap::from([(String::from("k"), 1)])) "{\"k\":1}";
    o_tree_new o_tree_new_call [default = BTreeMap::new()] [BTreeMap<String, i64>] "{}" (BTreeMap::from([(String::from("k"), 1)])) "{\"k\":1}";
    o_f64_spelled o_f64_spelled_call [default(json = "1.50")] [f64] "1.5" (2.5) "2.5";
    d_box d_box_call [default = 5] [Box<i64>] "5" (Box::new(7)) "7";
    d_opt_box d_opt_box_call [default = Some(5)] [Option<Box<i64>>] "5" (None) "null";
    d_box_vec d_box_vec_call [default = [1, 2]] [Box<Vec<i64>>] "[1,2]" (Box::new(vec![7])) "[7]";
    ]
    bare: [
    o_vecvec o_vecvec_call [default = vec![vec![72, 105], Vec::new()]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]" (vec![vec![1, 2]]) "[\"AQI=\"]";
    o_opt_vecu8 o_opt_vecu8_call [default = Some(vec![72, 105])] [Option<Vec<u8>>] "\"SGk=\"" (None) "null";
    o_f32 o_f32_call [default = 0.5] [f32] "0.5" (2.5f32) "2.5";
    o_f64_exp o_f64_exp_call [default = 1e2] [f64] "100.0" (2.5) "2.5";
    o_f64_int o_f64_int_call [default(json = "10000000000000000")] [f64] "1e16" (2.5) "2.5";
    o_map_new o_map_new_call [default = std::collections::HashMap::new()] [HashMap<String, i64>] "{}" (HashMap::from([(String::from("k"), 1)])) "{\"k\":1}";
    o_tree_new o_tree_new_call [default = BTreeMap::new()] [BTreeMap<String, i64>] "{}" (BTreeMap::from([(String::from("k"), 1)])) "{\"k\":1}";
    o_f64_spelled o_f64_spelled_call [default(json = "1.50")] [f64] "1.5" (2.5) "2.5";
    o_vec_new o_vec_new_call [default = Vec::new()] [Vec<i64>] "[]" (vec![7]) "[7]";
    o_vec_vec o_vec_vec_call [default = vec![1, 2]] [Vec<i64>] "[1,2]" (vec![7]) "[7]";
    o_string_from o_string_from_call [default = String::from("x")] [String] "\"x\"" (String::from("y")) "\"y\"";
    o_string_json o_string_json_call [default(json = "\"x\"")] [String] "\"x\"" (String::from("y")) "\"y\"";
    o_bytes_json o_bytes_json_call [default(json = "\"SGk=\"")] [Bytes] "\"SGk=\"" (Bytes(vec![1, 2])) "\"AQI=\"";
    ]
}

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn Owned>(Arc::new(Provider));
        provide::<dyn BareOwned>(Arc::new(Provider));
        borrowed::serve(Mount::new().interface::<dyn Owned>().interface::<dyn BareOwned>())
    })
}

#[test]
fn every_listed_form_is_a_default_of_every_type_it_fits() {
    let calls = calls(base());
    let faults: Vec<String> = calls
        .iter()
        .filter(|(_, got, want)| got != want)
        .map(|(cell, got, want)| format!("{cell}: got {got}, want {want}"))
        .collect();
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!(calls.len(), 22 * 2 + 13 * 2);
}

#[test]
fn the_export_is_the_description() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("owned-forms.interface.json");
    exported::export_to::<dyn Owned>(&path, Some("1.0.0")).expect("the export");
    let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/matrix/owned-forms.interface.json");
    assert!(std::fs::read(&path).unwrap() == std::fs::read(file).unwrap());
}
