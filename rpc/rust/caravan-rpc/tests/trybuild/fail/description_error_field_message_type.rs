// The provider's message is a `String`.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { message: &'static str },
    Other(RpcError),
}

fn main() {}
