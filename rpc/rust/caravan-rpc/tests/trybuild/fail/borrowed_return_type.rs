use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait BorrowedReturn: Send + Sync {
    fn peek(&self) -> Result<&str, RpcError>;
}

fn main() {}
