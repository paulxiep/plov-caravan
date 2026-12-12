// The code was changed: its default is 4, and the file says 3.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 4] retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
