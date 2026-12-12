// `LimitExceeded` is declared without details in the file, and has a
// `details` field here.
use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Serialize, Deserialize, WireShape)]
pub struct Receipt {
    pub id: String,
}

#[derive(Debug, Serialize, Deserialize, WireShape)]
pub struct CardDeclinedDetails {
    pub reason: String,
}

#[derive(Debug, WagonError)]
pub enum ChargeError {
    CardDeclined {
        message: String,
        details: CardDeclinedDetails,
    },
    LimitExceeded {
        message: String,
        details: Receipt,
    },
    Other(RpcError),
}

#[wagon(description = "../descriptions/charges.interface.json")]
pub trait Charges: Send + Sync {
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
}

fn main() {}
