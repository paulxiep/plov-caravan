// A struct field's wire name is Serde's: `#[wire(name = ...)]` on a field is
// refused with the attribute to write instead.
use caravan_rpc::WireShape;
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Record {
    #[wire(name = "self")]
    pub self_: String,
}

fn main() {}
