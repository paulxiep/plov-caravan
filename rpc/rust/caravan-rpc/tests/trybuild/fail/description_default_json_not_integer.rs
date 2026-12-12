// `3.0` is the same JSON value as the file's `3`, but it is not an integer
// token: an integer parameter's default is written as digits.
use caravan_rpc::{RpcError, wagon};

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default(json = "3.0")] retries: i64) -> Result<String, RpcError>;
}

fn main() {}
