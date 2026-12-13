// The file's interface is `Published`; this trait is `Stock`, and its
// `quantity` is `Units`, an `i64`, as the file states. The name is the one
// difference: the build states both names and nothing else.
use caravan_rpc::{RpcError, wagon};

pub type Units = i64;

#[wagon(description = "../descriptions/published.interface.json")]
pub trait Stock: Send + Sync {
    fn restock(&self, quantity: Units) -> Result<(), RpcError>;
}

fn main() {}
