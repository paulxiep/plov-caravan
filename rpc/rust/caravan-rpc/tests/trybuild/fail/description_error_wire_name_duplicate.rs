// Two variants cannot stand for one error.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { message: String },
    #[wire(name = "LimitExceeded")]
    Capped { message: String },
    Other(RpcError),
}

fn main() {}
