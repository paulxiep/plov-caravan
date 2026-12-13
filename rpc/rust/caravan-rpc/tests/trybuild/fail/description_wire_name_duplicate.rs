// Two members mapped to one wire name: two methods of a described wagon,
// and two parameters.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    fn ping(&self) -> Result<(), caravan_rpc::RpcError>;
    #[wire(name = "ping")]
    fn ping_again(&self) -> Result<(), caravan_rpc::RpcError>;
}

#[wagon]
pub trait Params: Send + Sync {
    fn call(
        &self,
        self_: String,
        #[wire(name = "self_")] other: String,
    ) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
