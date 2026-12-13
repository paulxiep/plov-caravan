//! Each spelling a refusal of a default advises builds where it was advised.
//!
//! A refused default names the spelling to write instead where one spelling
//! corrects the whole default. Here each such spelling stands at the type
//! the refusal was given for, on a described wagon: it builds against the
//! file, a call that leaves the argument out is given the file's value, and
//! the export writes the file byte for byte. `default_spellings.rs` takes
//! every spelling advised across its cells, at every kind of type, and
//! builds each the same way.
//!
//! | refused                               | advice                                 | here      |
//! |---------------------------------------|----------------------------------------|-----------|
//! | `5i64` at `u8`                        | `5`                                    | `plain`   |
//! | `"fast"` at an enum                   | `#[default(json = "\"fast\"")]`        | `mode`    |
//! | `HashMap::new()` at a struct          | `#[default(json = "{}")]`              | `empty`   |
//! | `Some(Some(1))` at `Option<i64>`      | `Some(1)`                              | `some`    |
//! | `5` at `Box<Option<i64>>`, at an alias of `Option<i64>` | `Some(5)`            | `boxed`, `aliased` |
//!
//! Bytes through an alias of `Bytes` take `b"Hi"` and the JSON form
//! (`alias`) alike.
//!
//! A refusal that no one spelling corrects states the facts and advises
//! nothing: `-0.0` at `f64` (the file states 0: `zero`, `zero_json`),
//! `9007199254740992` at `i64` (an `f64` holds it: `wide`), `5f64` at `u8`
//! (a float literal, no integer token: `suffixed`), `-5` at `u8`, `3.0` at
//! `i64` (`digits`), a string for an integer, an empty map for a struct with
//! a required field, and a form the build cannot read (`owned_defaults.rs`,
//! `borrowed_defaults.rs`).

#![cfg(all(feature = "client", feature = "server"))]

mod borrowed;
mod exported;

use std::path::Path;
use std::sync::{Arc, OnceLock};

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};

pub struct Provider;

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
pub enum Mode {
    #[serde(rename = "fast")]
    Fast,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Empty {}

pub type Alias = caravan_rpc::Bytes;

pub type OI = Option<i64>;

#[wagon(description = "matrix/advice.interface.json")]
pub trait Advice: Send + Sync {
    fn zero(&self, #[default = 0.0] p: f64) -> Result<f64, RpcError>;
    fn zero_json(&self, #[default(json = "0")] p: f64) -> Result<f64, RpcError>;
    fn wide(&self, #[default = 9007199254740992] p: f64) -> Result<f64, RpcError>;
    fn plain(&self, #[default = 5] p: u8) -> Result<u8, RpcError>;
    fn suffixed(&self, #[default = 5u8] p: u8) -> Result<u8, RpcError>;
    fn digits(&self, #[default = 3] p: i64) -> Result<i64, RpcError>;
    fn mode(&self, #[default(json = "\"fast\"")] p: Mode) -> Result<Mode, RpcError>;
    fn empty(&self, #[default(json = "{}")] p: Empty) -> Result<Empty, RpcError>;
    fn some(&self, #[default = Some(1)] p: Option<i64>) -> Result<Option<i64>, RpcError>;
    fn boxed(&self, #[default = Some(5)] p: Box<Option<i64>>) -> Result<Option<i64>, RpcError>;
    fn aliased(&self, #[default = Some(5)] p: OI) -> Result<OI, RpcError>;
    fn alias(&self, #[default(json = "\"SGk=\"")] p: Alias) -> Result<Alias, RpcError>;
}

impl Advice for Provider {
    fn zero(&self, p: f64) -> Result<f64, RpcError> {
        Ok(p)
    }
    fn zero_json(&self, p: f64) -> Result<f64, RpcError> {
        Ok(p)
    }
    fn wide(&self, p: f64) -> Result<f64, RpcError> {
        Ok(p)
    }
    fn plain(&self, p: u8) -> Result<u8, RpcError> {
        Ok(p)
    }
    fn suffixed(&self, p: u8) -> Result<u8, RpcError> {
        Ok(p)
    }
    fn digits(&self, p: i64) -> Result<i64, RpcError> {
        Ok(p)
    }
    fn mode(&self, p: Mode) -> Result<Mode, RpcError> {
        Ok(p)
    }
    fn empty(&self, p: Empty) -> Result<Empty, RpcError> {
        Ok(p)
    }
    fn some(&self, p: Option<i64>) -> Result<Option<i64>, RpcError> {
        Ok(p)
    }
    fn boxed(&self, p: Box<Option<i64>>) -> Result<Option<i64>, RpcError> {
        Ok(*p)
    }
    fn aliased(&self, p: OI) -> Result<OI, RpcError> {
        Ok(p)
    }
    fn alias(&self, p: Alias) -> Result<Alias, RpcError> {
        Ok(p)
    }
}

fn url() -> &'static str {
    static URL: OnceLock<String> = OnceLock::new();
    URL.get_or_init(|| {
        provide::<dyn Advice>(Arc::new(Provider));
        borrowed::serve(Mount::new().interface::<dyn Advice>())
    })
}

#[test]
fn each_advised_spelling_builds_and_applies_the_files_value() {
    let c = client_with::<AdviceHttpClient>(ClientOptions::new().url(url())).expect("the client");
    assert_eq!(c.zero_call().send().unwrap().to_bits(), 0f64.to_bits());
    assert_eq!(c.zero_json_call().send().unwrap().to_bits(), 0f64.to_bits());
    assert_eq!(c.wide_call().send().unwrap(), 9007199254740992.0);
    assert_eq!(c.plain_call().send().unwrap(), 5);
    assert_eq!(c.suffixed_call().send().unwrap(), 5);
    assert_eq!(c.digits_call().send().unwrap(), 3);
    assert_eq!(c.mode_call().send().unwrap(), Mode::Fast);
    assert_eq!(c.empty_call().send().unwrap(), Empty {});
    assert_eq!(c.some_call().send().unwrap(), Some(1));
    assert_eq!(c.boxed_call().send().unwrap(), Some(5));
    assert_eq!(c.aliased_call().send().unwrap(), Some(5));
    assert_eq!(c.alias_call().send().unwrap().0, b"Hi");
}

#[test]
fn the_export_is_the_description() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("advice.interface.json");
    exported::export_to::<dyn Advice>(&path, Some("1.0.0")).expect("the export");
    let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/matrix/advice.interface.json");
    let wrote = std::fs::read(&path).unwrap();
    assert!(wrote == std::fs::read(file).unwrap_or_default(), "{}", String::from_utf8_lossy(&wrote));
}
