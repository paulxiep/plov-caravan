// The struct is the right type, and one member differs from the file's.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Limits {
    pub max: i64,
    pub min: i64,
}

#[wagon(description = "../descriptions/default-limits.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default(json = "{\"max\": 10, \"min\": 2}")] limits: Limits) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
