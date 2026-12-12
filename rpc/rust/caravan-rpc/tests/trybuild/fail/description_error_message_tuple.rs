// A declared error written as a tuple variant: its message has no place.
use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Receipt {
    pub id: String,
}

#[derive(Debug, Serialize, Deserialize, WireShape)]
pub struct CardDeclinedDetails {
    pub reason: String,
}

#[derive(Debug, WagonError)]
pub enum ChargeError {
    CardDeclined(CardDeclinedDetails),
    LimitExceeded { message: String },
    Other(RpcError),
}

#[wagon(description = "../descriptions/charges.interface.json")]
pub trait Charges: Send + Sync {
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
}

fn main() {}
