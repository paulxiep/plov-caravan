// A declared error has two fields, `message` and `details`; any other is refused.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { message: String, retry_after: i64 },
    Other(RpcError),
}

fn main() {}
