// `#[wire(name = ...)]` names a variant; on the enum or on a field it means
// nothing, and is refused.
use caravan_rpc::{RpcError, WagonError};

#[derive(Debug, WagonError)]
#[wire(name = "Charge")]
pub enum OnTheEnum {
    LimitExceeded { message: String },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum OnAField {
    LimitExceeded {
        #[wire(name = "msg")]
        message: String,
    },
    Other(RpcError),
}

fn main() {}
