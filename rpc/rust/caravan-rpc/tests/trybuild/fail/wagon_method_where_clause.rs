// The provider is served as `dyn Trait`, on which a method bounded
// `Self: Sized` cannot be called.
use caravan_rpc::wagon;

#[wagon]
pub trait Runner: Send + Sync {
    fn run(&self) -> Result<String, caravan_rpc::RpcError>
    where
        Self: Sized;
}

fn main() {}
