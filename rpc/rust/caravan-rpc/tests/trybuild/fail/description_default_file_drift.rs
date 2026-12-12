// The file was changed: it says 5, and the code's default is 3.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-retries-drifted.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 3] retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
