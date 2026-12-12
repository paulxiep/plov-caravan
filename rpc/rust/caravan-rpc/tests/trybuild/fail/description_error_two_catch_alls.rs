// One catch-all: a second variant holding RpcError is refused.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { message: String },
    Other(RpcError),
    Rest(RpcError),
}

fn main() {}
