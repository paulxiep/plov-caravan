// A default's forms are read as written, never evaluated: `Vec::new()` is an
// empty list wherever `Vec` names something else, so where it names `String`
// the build refuses it against the file's `""`, rather than apply a value
// other than the file's.
use caravan_rpc::wagon;
use std::string::String as Vec;

#[wagon(description = "../descriptions/default-shadowed.interface.json")]
pub trait Shadowed: Send + Sync {
    fn named(&self, #[default = Vec::new()] p: Vec) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
