use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait MixedTrait: Send + Sync {
    fn sync_op(&self) -> Result<(), RpcError>;
    async fn async_op(&self) -> Result<(), RpcError>;
}

fn main() {}
