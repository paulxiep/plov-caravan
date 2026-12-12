// The file was changed: the details type has another required field, which
// the Rust struct lacks.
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
    },
    Other(RpcError),
}

#[wagon(description = "../descriptions/errors-details-fields.interface.json")]
pub trait Charges: Send + Sync {
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
}

fn main() {}
