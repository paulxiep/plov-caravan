// A declared error's message is on its variant: the provider writes it, the
// wire carries it with the error's code, and the caller matches the variant
// and reads the provider's exact words. What the method does not declare, or
// details that do not fit the declaration, arrive in the catch-all.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::errors::EncodeStructuredWireError as _;
use caravan_rpc::{
    ClientOptions, RpcError, RpcRemoteError, WagonError, WireShape, client_with, provide, wagon,
};
use serde::{Deserialize, Serialize};
use serde_json::json;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Receipt {
    pub id: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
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

#[wagon(description = "../descriptions/charges.interface.json")]
pub trait Charges: Send + Sync {
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
}

struct Till;

impl Charges for Till {
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError> {
        match amount_cents {
            n if n > 1000 => Err(ChargeError::LimitExceeded {
                message: format!("over by {}", n - 1000),
            }),
            13 => Err(ChargeError::CardDeclined {
                message: "the card was declined".to_string(),
                details: CardDeclinedDetails {
                    reason: "insufficient funds".to_string(),
                },
            }),
            _ => Ok(Receipt {
                id: format!("r-{amount_cents}"),
            }),
        }
    }
}

/// What a caller gets for a remote error with this code, message and details.
fn arrives(code: &str, message: &str, details: Option<serde_json::Value>) -> ChargeError {
    let remote = match details {
        Some(d) => RpcRemoteError::with_details(code, message, d),
        None => RpcRemoteError::new(code, message),
    };
    ChargeError::from(RpcError::Remote(remote))
}

fn main() {
    // The provider's side: the encoder the server uses.
    let mut sent = ChargeError::LimitExceeded {
        message: "over by 5".to_string(),
    };
    let wire = (&mut &mut caravan_rpc::errors::WireErrorEncoder(&mut sent)).__caravan_encode_wire_error();
    assert_eq!(wire.code, "LimitExceeded");
    assert_eq!(wire.message, "over by 5");
    assert_eq!(wire.details, None);
    assert_eq!(sent.to_string(), "over by 5");

    // The caller's side: a declared code with its message, and its details.
    match arrives("LimitExceeded", "over by 5", None) {
        ChargeError::LimitExceeded { message } => assert_eq!(message, "over by 5"),
        other => panic!("expected LimitExceeded, got {other:?}"),
    }
    match arrives("CardDeclined", "declined", Some(json!({"reason": "expired"}))) {
        ChargeError::CardDeclined { message, details } => {
            assert_eq!(message, "declined");
            assert_eq!(details.reason, "expired");
        }
        other => panic!("expected CardDeclined, got {other:?}"),
    }

    // The catch-all: an undeclared code, a declared code whose details do not
    // fit, and a code declared without details that arrives with them.
    for (code, details) in [
        ("FraudSuspected", Some(json!({"score": 97}))),
        ("CardDeclined", None),
        ("CardDeclined", Some(json!({"reason": 7}))),
        ("LimitExceeded", Some(json!({"over": 5}))),
    ] {
        match arrives(code, "said so", details.clone()) {
            ChargeError::Other(RpcError::Remote(r)) => {
                assert_eq!(r.code, code);
                assert_eq!(r.message, "said so");
                assert_eq!(r.details, details);
            }
            other => panic!("expected the catch-all for {code}, got {other:?}"),
        }
    }

    // Through a real call: the server encodes, the client decodes.
    provide::<dyn Charges>(Arc::new(Till));
    let base = loopback::serve::<dyn Charges>();
    let charges = client_with::<dyn Charges>(ClientOptions::new().url(&base)).expect("the client");
    match charges.charge(1005) {
        Err(ChargeError::LimitExceeded { message }) => assert_eq!(message, "over by 5"),
        other => panic!("expected LimitExceeded, got {other:?}"),
    }
    match charges.charge(13) {
        Err(ChargeError::CardDeclined { message, details }) => {
            assert_eq!(message, "the card was declined");
            assert_eq!(details.reason, "insufficient funds");
        }
        other => panic!("expected CardDeclined, got {other:?}"),
    }
    assert_eq!(charges.charge(7).expect("a receipt").id, "r-7");
}
