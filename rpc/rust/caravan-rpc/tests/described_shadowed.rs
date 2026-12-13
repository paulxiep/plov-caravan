//! A described wagon applies the value its file records, whatever the
//! author's scope means by the names its defaults use.
//!
//! The build reads a default's forms as written and never evaluates them: it
//! compares the value read with the file's, an export records the value
//! read, and the provider decodes that value at each call that leaves the
//! argument out. So where a module has a `vec!` of its own (one that adds 10
//! to each element), a function `Some` that ignores its argument, a constant
//! `None` that is `Some(5)`, `HashMap` naming a `BTreeMap` and `List` naming
//! `Vec`, each wagon below builds against its file, applies the file's
//! value, not what the author's names would make of the tokens, and exports
//! that file byte for byte. Where the value read is no value of the type
//! (`String` renamed `Vec`, defaulted to `Vec::new()`), the build fails
//! (`trybuild/fail/description_default_shadowed.rs`).

#![cfg(all(feature = "client", feature = "server"))]

mod borrowed;
mod exported;

use std::collections::BTreeMap;
use std::path::Path;
use std::sync::{Arc, OnceLock};

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, client_with, provide};

pub struct Provider;

pub mod local_vec {
    use caravan_rpc::{RpcError, wagon};
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }

    #[wagon(description = "matrix/shadow-vec.interface.json")]
    pub trait ShadowVec: Send + Sync {
        fn list(&self, #[default = vec![1, 2]] p: Vec<i64>) -> Result<Vec<i64>, RpcError>;
        fn opt(&self, #[default = Some(vec![1, 2])] p: Option<Vec<i64>>) -> Result<Option<Vec<i64>>, RpcError>;
        fn bytes(&self, #[default = vec![72, 105]] p: Vec<u8>) -> Result<Vec<u8>, RpcError>;
    }

    impl ShadowVec for super::Provider {
        fn list(&self, p: Vec<i64>) -> Result<Vec<i64>, RpcError> {
            Ok(p)
        }
        fn opt(&self, p: Option<Vec<i64>>) -> Result<Option<Vec<i64>>, RpcError> {
            Ok(p)
        }
        fn bytes(&self, p: Vec<u8>) -> Result<Vec<u8>, RpcError> {
            Ok(p)
        }
    }

    /// What the module's `vec!` makes of the same tokens.
    pub fn own() -> Vec<i64> {
        vec![1, 2]
    }
}

pub mod named_some {
    use caravan_rpc::{RpcError, wagon};

    #[allow(non_snake_case)]
    pub fn Some(_x: &str) -> ::core::option::Option<String> {
        ::core::option::Option::Some(String::from("user"))
    }

    #[allow(non_upper_case_globals)]
    pub const None: ::core::option::Option<i64> = ::core::option::Option::Some(5);

    #[wagon(description = "matrix/shadow-some.interface.json")]
    pub trait ShadowSome: Send + Sync {
        fn owned(&self, #[default = Some("x")] p: Option<String>) -> Result<Option<String>, RpcError>;
        fn borrowed(&self, #[default = Some("x")] p: Option<&str>) -> Result<Option<String>, RpcError>;
        fn none(&self, #[default = None] p: Option<i64>) -> Result<Option<i64>, RpcError>;
    }

    impl ShadowSome for super::Provider {
        fn owned(&self, p: Option<String>) -> Result<Option<String>, RpcError> {
            Ok(p)
        }
        fn borrowed(&self, p: Option<&str>) -> Result<Option<String>, RpcError> {
            Ok(p.map(str::to_string))
        }
        fn none(&self, p: Option<i64>) -> Result<Option<i64>, RpcError> {
            Ok(p)
        }
    }
}

pub mod renamed {
    use caravan_rpc::{RpcError, wagon};
    use std::collections::BTreeMap as HashMap;
    use std::vec::Vec as List;

    #[wagon(description = "matrix/shadow-names.interface.json")]
    pub trait ShadowNames: Send + Sync {
        fn map(&self, #[default = HashMap::new()] p: HashMap<String, i64>) -> Result<HashMap<String, i64>, RpcError>;
        fn list(&self, #[default = vec![1, 2]] p: List<i64>) -> Result<List<i64>, RpcError>;
    }

    impl ShadowNames for super::Provider {
        fn map(&self, p: HashMap<String, i64>) -> Result<HashMap<String, i64>, RpcError> {
            Ok(p)
        }
        fn list(&self, p: List<i64>) -> Result<List<i64>, RpcError> {
            Ok(p)
        }
    }
}

fn url() -> &'static str {
    static URL: OnceLock<String> = OnceLock::new();
    URL.get_or_init(|| {
        provide::<dyn local_vec::ShadowVec>(Arc::new(Provider));
        provide::<dyn named_some::ShadowSome>(Arc::new(Provider));
        provide::<dyn renamed::ShadowNames>(Arc::new(Provider));
        borrowed::serve(
            Mount::new()
                .interface::<dyn local_vec::ShadowVec>()
                .interface::<dyn named_some::ShadowSome>()
                .interface::<dyn renamed::ShadowNames>(),
        )
    })
}

#[test]
fn a_described_wagon_applies_its_files_values() {
    let options = || ClientOptions::new().url(url());
    let v = client_with::<local_vec::ShadowVecHttpClient>(options()).expect("the client");
    assert_eq!(local_vec::own(), [11, 12]);
    assert_eq!(v.list_call().send().unwrap(), [1, 2]);
    assert_eq!(v.opt_call().send().unwrap(), Some(vec![1, 2]));
    assert_eq!(v.bytes_call().send().unwrap(), b"Hi");
    let s = client_with::<named_some::ShadowSomeHttpClient>(options()).expect("the client");
    assert_eq!(named_some::Some("x").as_deref(), Some("user"));
    assert_eq!(s.owned_call().send().unwrap().as_deref(), Some("x"));
    assert_eq!(s.borrowed_call().send().unwrap().as_deref(), Some("x"));
    assert_eq!(named_some::None, Some(5));
    assert_eq!(s.none_call().send().unwrap(), None);
    let n = client_with::<renamed::ShadowNamesHttpClient>(options()).expect("the client");
    assert_eq!(n.map_call().send().unwrap(), BTreeMap::new());
    assert_eq!(n.list_call().send().unwrap(), [1, 2]);
}

#[test]
fn the_export_records_the_files_values() {
    let dir = tempfile::tempdir().unwrap();
    let manifest = Path::new(env!("CARGO_MANIFEST_DIR"));
    for (name, wrote) in [
        (
            "shadow-vec.interface.json",
            exported::export_to::<dyn local_vec::ShadowVec>(&dir.path().join("shadow-vec.interface.json"), Some("1.0.0")),
        ),
        (
            "shadow-some.interface.json",
            exported::export_to::<dyn named_some::ShadowSome>(&dir.path().join("shadow-some.interface.json"), Some("1.0.0")),
        ),
        (
            "shadow-names.interface.json",
            exported::export_to::<dyn renamed::ShadowNames>(&dir.path().join("shadow-names.interface.json"), Some("1.0.0")),
        ),
    ] {
        let wrote = wrote.expect("the export");
        let file = manifest.join("tests/matrix").join(name);
        assert!(
            std::fs::read(&wrote).unwrap() == std::fs::read(&file).unwrap(),
            "{name}:\n{}",
            String::from_utf8_lossy(&std::fs::read(&wrote).unwrap())
        );
    }
}
