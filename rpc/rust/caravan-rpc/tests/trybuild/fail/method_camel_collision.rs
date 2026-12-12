// Two methods whose names differ only in an underscore: the code the trait
// generates is named from each method's name, so the two would name the same
// items. The wagon's own error names both methods, on the second.
use caravan_rpc::wagon;

#[wagon]
pub trait T: Send + Sync {
    fn item_2(&self) -> Result<String, caravan_rpc::RpcError>;
    fn item2(&self) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
