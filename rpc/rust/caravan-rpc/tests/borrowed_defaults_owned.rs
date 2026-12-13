//! The rows of `borrowed_defaults.rs` with owned parameters, each default
//! written as the JSON the borrowed parameter's Rust form stands for, built
//! against the same description: the build compares each default with the
//! file's, and the export of this wagon is that file byte for byte, so every
//! default a borrowed parameter writes in Rust is the JSON value an owned one
//! states. A call that leaves each argument out returns that value.

#![cfg(all(feature = "client", feature = "server"))]

mod borrowed;
mod exported;

use std::collections::{BTreeMap, HashMap};
use std::path::Path;
use std::sync::Arc;

use borrowed::{Filter, Provider, Shade, expected, got};
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::Value;

macro_rules! rows {
    ($(
        $m:ident $c:ident [$($attr:tt)*] [$($b:tt)*] [$($o:tt)*] $json:literal
        ($own:expr) ($sup:expr) $sup_json:literal;
    )*) => {
        /// The owned forms, each default written as JSON, against the
        /// borrowed forms' description.
        #[wagon(description = "matrix/borrowed.interface.json")]
        pub trait Borrowed: Send + Sync {
            $( fn $m(&self, #[default(json = $json)] p: $($o)*) -> Result<$($o)*, RpcError>; )*
        }

        impl Borrowed for Provider {
            $( fn $m(&self, p: $($o)*) -> Result<$($o)*, RpcError> { Ok(p) } )*
        }

        /// Each cell: `(where, what the call returned, what it should have)`.
        fn calls(url: &str) -> Vec<(String, Value, Value)> {
            let client = client_with::<BorrowedHttpClient>(ClientOptions::new().url(url))
                .expect("the client");
            let mut out = Vec::new();
            $(
                let (m, owned) = (stringify!($m), stringify!($($o)*));
                out.push((format!("{m}, owned, left out"), got(client.$c().send()), expected($json, owned)));
            )*
            out
        }
    };
}

include!("borrowed/rows.rs");

#[test]
fn the_owned_forms_state_the_same_defaults() {
    provide::<dyn Borrowed>(Arc::new(Provider));
    let url = borrowed::serve(Mount::new().interface::<dyn Borrowed>());
    let calls = calls(&url);
    let faults: Vec<String> = calls
        .iter()
        .filter(|(_, got, want)| got != want)
        .map(|(cell, got, want)| format!("{cell}: got {got}, want {want}"))
        .collect();
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!(calls.len(), 55);

    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("borrowed.interface.json");
    exported::export_to::<dyn Borrowed>(&path, Some("1.0.0")).expect("the export");
    let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/matrix/borrowed.interface.json");
    assert!(std::fs::read(&path).unwrap() == std::fs::read(file).unwrap());
}
