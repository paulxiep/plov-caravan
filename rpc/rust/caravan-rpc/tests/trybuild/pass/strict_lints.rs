// A crate that denies the documentation and reachability lints builds a
// generated caller and a hand-written described wagon.
#![deny(warnings, missing_docs, missing_debug_implementations, unreachable_pub)]
//! A crate with strict lints.

use caravan_rpc::{RpcError, wagon};

/// The generated caller of `Calls`.
pub mod calls {
    caravan_rpc::include_interface!("../descriptions/default-retries.interface.json");
}

/// A described wagon written by hand.
#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    /// Run, retrying.
    fn run(&self, #[default = 3] retries: i64) -> Result<String, RpcError>;
}

fn main() {}
