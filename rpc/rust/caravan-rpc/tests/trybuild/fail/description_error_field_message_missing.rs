// A declared error always carries the provider's message.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { details: String },
    Other(RpcError),
}

fn main() {}
