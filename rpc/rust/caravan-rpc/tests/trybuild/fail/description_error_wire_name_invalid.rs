// An error's name is `^[A-Z][A-Za-z0-9]*$`, so `#[wire(name = ...)]` cannot
// give it another one.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    #[wire(name = "limit exceeded")]
    LimitExceeded { message: String },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum Lower {
    #[wire(name = "limitExceeded")]
    LimitExceeded { message: String },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum Spelled {
    #[allow(non_camel_case_types)]
    limit_exceeded { message: String },
    Other(RpcError),
}

fn main() {}
