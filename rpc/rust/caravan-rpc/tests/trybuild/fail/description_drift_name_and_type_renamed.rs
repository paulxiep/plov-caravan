// The trait of `description_drift_name_and_type`, given the file's name: the
// names agree, and the check of the types reports the string where the file
// has an integer.
use caravan_rpc::{RpcError, wagon};

pub type Units = String;

#[wagon(name = "Published", description = "../descriptions/published.interface.json")]
pub trait Stock: Send + Sync {
    fn restock(&self, quantity: Units) -> Result<(), RpcError>;
}

fn main() {}
