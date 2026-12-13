// A valid description whose result nests 252 list levels: the reader accepts
// it, and the macro refuses to bind it, naming the method and the result.
use caravan_rpc::wagon;

#[wagon(
    description = "../../../../../../conformance/wire/testdata/canonical/accept/nesting-type-limit.interface.json"
)]
pub trait Nested: Send + Sync {
    fn get(&self) -> Result<Vec<String>, caravan_rpc::RpcError>;
}

fn main() {}
