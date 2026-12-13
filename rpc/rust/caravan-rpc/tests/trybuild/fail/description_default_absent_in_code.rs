// The file gives the parameter a default, and the code does not.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
