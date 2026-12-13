// A default the check cannot read as a JSON value: any expression other than
// the accepted forms is refused, with the forms to write instead.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-retries.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = 1 + 2] retries: i64) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
