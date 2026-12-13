// A whole float is the same JSON value as the file's integer, so the
// description check passes; the integer parameter then refuses the float
// literal, which is no integer token, as it refuses `#[default(json = "3.0")]`.
use caravan_rpc::{RpcError, wagon};

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 3.0] retries: i64) -> Result<String, RpcError>;
}

fn main() {}
