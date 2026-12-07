use caravan_rpc::{RpcError, wagon};

#[wagon]
pub trait BadBorrowedArg: Send + Sync {
    fn process(&self, items: Vec<&str>) -> Result<(), RpcError>;
}

fn main() {}
