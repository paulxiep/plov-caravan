// The code gives the parameter a default, and the file does not.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-none.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 3] retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
