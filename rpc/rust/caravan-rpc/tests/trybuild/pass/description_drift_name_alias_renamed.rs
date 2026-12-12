// The trait of `description_drift_name_alias_agrees`, given the file's name:
// it builds.
use caravan_rpc::{RpcError, wagon};

pub type Units = i64;

#[wagon(name = "Published", description = "../descriptions/published.interface.json")]
pub trait Stock: Send + Sync {
    fn restock(&self, quantity: Units) -> Result<(), RpcError>;
}

fn main() {}
