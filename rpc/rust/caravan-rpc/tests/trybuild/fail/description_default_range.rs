// An integer outside ±(2^53 - 1) is no value of an integer type on the wire,
// and the build says so of the parameter's type.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 9007199254740992] retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
