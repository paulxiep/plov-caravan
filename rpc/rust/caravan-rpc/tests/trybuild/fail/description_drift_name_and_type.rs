// The file's interface is `Published`, and its `quantity` is an integer; this
// trait is `Stock`, and its `quantity` is `Units`, a `String`. The build
// states both names, and the check of the types runs in the same build and
// reports the string where the file has an integer.
use caravan_rpc::{RpcError, wagon};

pub type Units = String;

#[wagon(description = "../descriptions/published.interface.json")]
pub trait Stock: Send + Sync {
    fn restock(&self, quantity: Units) -> Result<(), RpcError>;
}

fn main() {}
