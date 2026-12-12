// The error type is a plain enum: no generics, no lifetimes.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError<T> {
    LimitExceeded { message: String, extra: T },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum Borrowed<'a> {
    LimitExceeded { message: &'a str },
    Other(RpcError),
}

fn main() {}
