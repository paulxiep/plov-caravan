// The JSON is valid, but it is not a value of the struct parameter's type: a
// string where the struct belongs.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Limits {
    pub max: i64,
    pub min: i64,
}

#[wagon(description = "../descriptions/default-limits.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default(json = "\"x\"")] limits: Limits) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
