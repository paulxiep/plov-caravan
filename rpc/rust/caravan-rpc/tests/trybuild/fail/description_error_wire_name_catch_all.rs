// The catch-all holds any code, so it has no error name to give.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
pub enum ChargeError {
    LimitExceeded { message: String },
    #[wire(name = "Other")]
    Rest(RpcError),
}

fn main() {}
