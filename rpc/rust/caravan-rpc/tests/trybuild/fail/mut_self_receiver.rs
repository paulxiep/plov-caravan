use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait MutSelfTrait: Send + Sync {
    fn bump(&mut self) -> Result<usize, RpcError>;
}

fn main() {}
