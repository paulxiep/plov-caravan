// A wire name that is not valid in the format: a method's name is
// `^[a-z][a-z0-9_]*$`. A method's wire name is read on a described wagon.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    #[wire(name = "Self")]
    fn self_(&self) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
