// A bare wagon's method keeps its attributes: `#[wire(name = ...)]` there is
// read only on a described wagon, so with no attribute macro of that name in
// scope the compiler finds none.
use caravan_rpc::wagon;

#[wagon]
pub trait Plain: Send + Sync {
    #[wire(name = "renamed")]
    fn named(&self) -> Result<i64, caravan_rpc::RpcError>;
}

fn main() {}
