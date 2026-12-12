// A description file that does not exist yet: the build says how to create it.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/not-exported-yet.interface.json")]
pub trait Ledger: Send + Sync {
    fn balance(&self) -> Result<i64, caravan_rpc::RpcError>;
}

fn main() {}
