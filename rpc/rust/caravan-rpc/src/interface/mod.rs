//! Interface descriptions (`wire/interface.md`): the support a described
//! wagon's generated code calls, and the export of a description from Rust.
//!
//! Only [`export::export`] is public API, re-exported as `caravan_rpc::export`.
//! Everything else is reached by generated code through
//! `caravan_rpc::__macro_support` and may change without notice.
//!
//! | Module | Holds |
//! |---|---|
//! | [`shape`] | The compile-time shape of a Rust type, implemented by `#[derive(WireShape)]` and for the wire's leaf and container types |
//! | [`check`] | The `const` checks `#[wagon(description = "…")]` emits |
//! | [`model`] | The run-time model of a description, built from the Rust declarations |
//! | [`writer`] | The exact bytes of a description (`wire/interface.md` §10) |
//! | [`digest`] | The SHA-256 digest of a description's bytes |
//! | [`depth`] | The build's depth limit, applied by an export before it writes |
//! | [`export`] | Writing a description from a described trait |
//! | [`presence`] | The required-field check on a described wagon's arguments and results |

pub mod check;
pub mod depth;
pub mod digest;
pub mod export;
mod kept;
pub mod model;
pub mod presence;
pub mod shape;
pub mod writer;
