//! Use `#[wagon]` on a trait, or `include_interface!("sample.interface.json")`.

// #[wagon]
// pub trait Commented {}

/* #[wagon]
pub trait Blocked {} */

/// ```ignore
/// #[caravan_rpc::wagon]
/// pub trait Documented {}
/// ```
pub const EXAMPLE: &str = "#[wagon] pub trait Quoted {}";

pub const RAW: &str = r#"caravan_rpc::include_interface!("sample.interface.json");"#;
