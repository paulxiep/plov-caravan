//! A method's declared errors (`#[derive(WagonError)]`) through a real described
//! wagon, served and called in this process: what a provider's `Err(..)` puts on
//! the wire, byte for byte, and which variant a caller gets for each answer.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;
mod support;

use std::error::Error as _;
use std::sync::{Arc, Mutex, OnceLock};

use caravan_rpc::{
    ClientOptions, RpcContractError, RpcError, RpcRemoteError, RpcTransportError, WagonError,
    WireShape, client_with, provide, wagon,
};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Receipt {
    pub id: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct CardDeclinedDetails {
    pub reason: String,
    pub attempts: i64,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct OverdrawnDetails {
    pub balance: i64,
}

/// `Other` is a declared error's name here. Only the shape decides which
/// variant is the catch-all, and that is `Unknown(RpcError)`.
#[derive(Debug, WagonError)]
pub enum ChargeError {
    CardDeclined {
        message: String,
        details: CardDeclinedDetails,
    },
    LimitExceeded {
        message: String,
    },
    Other {
        message: String,
    },
    Unknown(RpcError),
}

/// The catch-all is called `Other` here, and an error `Other` is not declared.
#[derive(Debug, WagonError)]
pub enum BalanceError {
    Overdrawn {
        message: String,
        details: OverdrawnDetails,
    },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum PingError {
    LimitExceeded { message: String },
    Rest(RpcError),
}

#[wagon(description = "trybuild/descriptions/ledger.interface.json")]
pub trait Ledger: Send + Sync {
    fn balance(&self, account: String) -> Result<i64, BalanceError>;
    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
    fn ping(&self) -> Result<(), PingError>;
}

/// A message with characters JSON escapes, and some it does not.
const AWKWARD: &str = "say \"hi\" \\ back\nline\ttab \u{1} \u{7f} é 日本語 \u{1f600} </tag> \u{2028}";

/// The same message as the wire spells it.
const AWKWARD_ON_WIRE: &str =
    "say \\\"hi\\\" \\\\ back\\nline\\ttab \\u0001 \u{7f} é 日本語 \u{1f600} </tag> \u{2028}";

/// What `ping` answers next (it takes no argument to choose by).
static PING_NEXT: Mutex<Option<PingError>> = Mutex::new(None);

struct Bank;

fn remote(code: &str, message: &str, details: Option<Value>) -> RpcError {
    RpcError::Remote(match details {
        Some(d) => RpcRemoteError::with_details(code, message, d),
        None => RpcRemoteError::new(code, message),
    })
}

impl Ledger for Bank {
    fn balance(&self, account: String) -> Result<i64, BalanceError> {
        match account.as_str() {
            "rich" => Ok(1000),
            "poor" => Err(BalanceError::Overdrawn {
                message: "below zero".to_string(),
                details: OverdrawnDetails { balance: -5 },
            }),
            // Details the wire cannot carry: an integer outside ±(2^53 − 1).
            "huge" => Err(BalanceError::Overdrawn {
                message: "too far below zero".to_string(),
                details: OverdrawnDetails { balance: i64::MIN },
            }),
            // A declared error the method does not list: any code goes
            // through the catch-all.
            "other" => Err(BalanceError::Other(remote(
                "CardDeclined",
                "not a balance error",
                Some(json!({"reason": "x", "attempts": 1})),
            ))),
            // `Other` is not declared for this method, but the code arrives.
            "unlisted-other" => Err(BalanceError::Other(remote("Other", "nothing", None))),
            "transport" => Err(BalanceError::Other(RpcError::Transport(
                RpcTransportError::new(503, "Unavailable", "the upstream is down"),
            ))),
            "contract" => Err(BalanceError::Other(RpcError::Contract(
                RpcContractError::new(400, "bad-argument", "bad thing"),
            ))),
            _ => Ok(0),
        }
    }

    fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError> {
        match amount_cents {
            1 => Err(ChargeError::LimitExceeded {
                message: "over the limit".to_string(),
            }),
            2 => Err(ChargeError::CardDeclined {
                message: "the card was declined".to_string(),
                details: CardDeclinedDetails {
                    reason: "insufficient funds".to_string(),
                    attempts: 2,
                },
            }),
            3 => Err(ChargeError::Other {
                message: "something else".to_string(),
            }),
            // A code nobody declared, with details.
            4 => Err(ChargeError::Unknown(remote(
                "FraudSuspected",
                "looks wrong",
                Some(json!({"score": 97, "flags": ["a", "b"]})),
            ))),
            // Declared with details, details that are not the declared type.
            5 => Err(ChargeError::Unknown(remote(
                "CardDeclined",
                "bad details",
                Some(json!({"reason": 7, "attempts": 1})),
            ))),
            // Declared with details, none sent.
            6 => Err(ChargeError::Unknown(remote("CardDeclined", "no details", None))),
            // Declared without details, details sent.
            7 => Err(ChargeError::Unknown(remote(
                "LimitExceeded",
                "with details",
                Some(json!({"over": 5})),
            ))),
            // Declared without details, `null` details sent: the same as none.
            8 => Err(ChargeError::Unknown(remote(
                "LimitExceeded",
                "null details",
                Some(Value::Null),
            ))),
            // Declared with details, `null` details sent: the same as none.
            9 => Err(ChargeError::Unknown(remote(
                "CardDeclined",
                "null details",
                Some(Value::Null),
            ))),
            // Declared in the file, listed by another method, not by this one.
            10 => Err(ChargeError::Unknown(remote(
                "Overdrawn",
                "not for charge",
                Some(json!({"balance": -1})),
            ))),
            // A message with characters JSON escapes, and non-ASCII text.
            11 => Err(ChargeError::LimitExceeded {
                message: AWKWARD.to_string(),
            }),
            12 => Err(ChargeError::CardDeclined {
                message: AWKWARD.to_string(),
                details: CardDeclinedDetails {
                    reason: AWKWARD.to_string(),
                    attempts: 9_007_199_254_740_991,
                },
            }),
            // Declared with details; the details have a field it does not.
            13 => Err(ChargeError::Unknown(remote(
                "CardDeclined",
                "closed struct",
                Some(json!({"reason": "r", "attempts": 1, "extra": true})),
            ))),
            // Declared with details; the details are a list.
            14 => Err(ChargeError::Unknown(remote(
                "CardDeclined",
                "a list",
                Some(json!(["r", 1])),
            ))),
            // A code that is lower case, empty message.
            15 => Err(ChargeError::Unknown(remote("limitExceeded", "", None))),
            // Any other error, sent as the catch-all holds it.
            16 => Err(ChargeError::Unknown(RpcError::Transport(
                RpcTransportError::new(502, "Upstream", "gateway down"),
            ))),
            // Declared, with an empty message.
            17 => Err(ChargeError::Other {
                message: String::new(),
            }),
            n => Ok(Receipt {
                id: format!("r-{n}"),
            }),
        }
    }

    fn ping(&self) -> Result<(), PingError> {
        match PING_NEXT.lock().expect("lock").take() {
            Some(e) => Err(e),
            None => Ok(()),
        }
    }
}

/// The address of the served ledger. The first test to ask starts it.
fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn Ledger>(Arc::new(Bank));
        loopback::serve::<dyn Ledger>()
    })
}

fn ledger() -> Arc<dyn Ledger> {
    client_with::<dyn Ledger>(ClientOptions::new().url(base())).expect("the client")
}

/// A raw call: the status and the exact body.
fn raw(method: &str, args: Value) -> (u16, String) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/Ledger/{method}", base()))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Ledger@1.0.0")
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    let body = response.text().expect("a body");
    support::answer(status, body.as_bytes());
    (status, body)
}

fn charge_on_wire(amount: i64) -> String {
    let (status, body) = raw("charge", json!({ "amount_cents": amount }));
    assert_eq!(status, 200, "{body}");
    body
}

// ---------------------------------------------------------------------------
// Sending: what the provider's `Err(..)` puts on the wire
// ---------------------------------------------------------------------------

#[test]
fn a_declared_error_without_details_sends_its_code_and_message() {
    assert_eq!(
        charge_on_wire(1),
        r#"{"ok":false,"error":{"code":"LimitExceeded","message":"over the limit"}}"#
    );
}

#[test]
fn a_declared_error_with_details_sends_them_encoded() {
    assert_eq!(
        charge_on_wire(2),
        r#"{"ok":false,"error":{"code":"CardDeclined","message":"the card was declined","details":{"reason":"insufficient funds","attempts":2}}}"#
    );
}

#[test]
fn an_error_named_other_is_a_declared_error() {
    assert_eq!(
        charge_on_wire(3),
        r#"{"ok":false,"error":{"code":"Other","message":"something else"}}"#
    );
    assert_eq!(
        charge_on_wire(17),
        r#"{"ok":false,"error":{"code":"Other","message":""}}"#
    );
}

#[test]
fn the_catch_all_sends_the_error_it_holds() {
    // Any code, any details, through a remote error.
    assert_eq!(
        charge_on_wire(4),
        r#"{"ok":false,"error":{"code":"FraudSuspected","message":"looks wrong","details":{"score":97,"flags":["a","b"]}}}"#
    );
    assert_eq!(
        charge_on_wire(7),
        r#"{"ok":false,"error":{"code":"LimitExceeded","message":"with details","details":{"over":5}}}"#
    );
    assert_eq!(
        charge_on_wire(8),
        r#"{"ok":false,"error":{"code":"LimitExceeded","message":"null details","details":null}}"#
    );
    assert_eq!(
        charge_on_wire(15),
        r#"{"ok":false,"error":{"code":"limitExceeded","message":""}}"#
    );
    // An error that is not a remote one goes as it is sent today: its code
    // and message, no details.
    assert_eq!(
        charge_on_wire(16),
        r#"{"ok":false,"error":{"code":"Upstream","message":"gateway down"}}"#
    );
}

#[test]
fn a_message_with_characters_json_escapes_is_sent_escaped_and_the_rest_as_is() {
    assert_eq!(
        charge_on_wire(11),
        format!(
            r#"{{"ok":false,"error":{{"code":"LimitExceeded","message":"{AWKWARD_ON_WIRE}"}}}}"#
        )
    );
    assert_eq!(
        charge_on_wire(12),
        format!(
            r#"{{"ok":false,"error":{{"code":"CardDeclined","message":"{AWKWARD_ON_WIRE}","details":{{"reason":"{AWKWARD_ON_WIRE}","attempts":9007199254740991}}}}}}"#
        )
    );
}

#[test]
fn details_the_wire_cannot_carry_fail_the_call_instead_of_being_dropped() {
    let (status, body) = raw("balance", json!({ "account": "huge" }));
    assert_eq!(status, 500, "{body}");
    let answer: Value = serde_json::from_str(&body).expect("JSON");
    assert_eq!(answer["ok"], json!(false));
    assert_ne!(answer["error"]["code"], json!("Overdrawn"), "{body}");
    assert!(!body.contains("too far below zero"), "{body}");
}

#[test]
fn a_provider_that_succeeds_still_answers() {
    let (status, body) = raw("balance", json!({ "account": "rich" }));
    assert_eq!((status, body.as_str()), (200, r#"{"ok":true,"result":1000}"#));
}

// ---------------------------------------------------------------------------
// Receiving: which variant a caller gets
// ---------------------------------------------------------------------------

/// The remote error in the catch-all, as it arrived.
fn caught(e: ChargeError) -> RpcRemoteError {
    match e {
        ChargeError::Unknown(RpcError::Remote(r)) => r,
        other => panic!("expected the catch-all with a remote error, got {other:?}"),
    }
}

#[test]
fn a_declared_code_arrives_as_its_variant_with_the_providers_message() {
    let ledger = ledger();
    match ledger.charge(1) {
        Err(ChargeError::LimitExceeded { message }) => assert_eq!(message, "over the limit"),
        other => panic!("{other:?}"),
    }
    match ledger.charge(2) {
        Err(ChargeError::CardDeclined { message, details }) => {
            assert_eq!(message, "the card was declined");
            assert_eq!(
                details,
                CardDeclinedDetails {
                    reason: "insufficient funds".to_string(),
                    attempts: 2
                }
            );
        }
        other => panic!("{other:?}"),
    }
    match ledger.charge(3) {
        Err(ChargeError::Other { message }) => assert_eq!(message, "something else"),
        other => panic!("{other:?}"),
    }
    match ledger.charge(17) {
        Err(ChargeError::Other { message }) => assert_eq!(message, ""),
        other => panic!("{other:?}"),
    }
    match ledger.balance("poor".to_string()) {
        Err(BalanceError::Overdrawn { message, details }) => {
            assert_eq!(message, "below zero");
            assert_eq!(details.balance, -5);
        }
        other => panic!("{other:?}"),
    }
    assert_eq!(ledger.charge(99).expect("a receipt").id, "r-99");
    assert_eq!(ledger.balance("rich".to_string()).expect("a balance"), 1000);
}

#[test]
fn a_message_with_awkward_characters_arrives_unchanged() {
    let ledger = ledger();
    match ledger.charge(11) {
        Err(ChargeError::LimitExceeded { message }) => assert_eq!(message, AWKWARD),
        other => panic!("{other:?}"),
    }
    match ledger.charge(12) {
        Err(ChargeError::CardDeclined { message, details }) => {
            assert_eq!(message, AWKWARD);
            assert_eq!(details.reason, AWKWARD);
            assert_eq!(details.attempts, 9_007_199_254_740_991);
        }
        other => panic!("{other:?}"),
    }
}

#[test]
fn an_undeclared_code_arrives_in_the_catch_all_intact() {
    let r = caught(ledger().charge(4).expect_err("an error"));
    assert_eq!(r.code, "FraudSuspected");
    assert_eq!(r.message, "looks wrong");
    assert_eq!(r.details, Some(json!({"score": 97, "flags": ["a", "b"]})));
    // The code is matched whole, with its case.
    let r = caught(ledger().charge(15).expect_err("an error"));
    assert_eq!((r.code.as_str(), r.message.as_str(), r.details), ("limitExceeded", "", None));
}

#[test]
fn details_that_do_not_decode_arrive_in_the_catch_all_intact() {
    for (amount, message, details) in [
        (5, "bad details", Some(json!({"reason": 7, "attempts": 1}))),
        (13, "closed struct", Some(json!({"reason": "r", "attempts": 1, "extra": true}))),
        (14, "a list", Some(json!(["r", 1]))),
    ] {
        let r = caught(ledger().charge(amount).expect_err("an error"));
        assert_eq!(r.code, "CardDeclined", "{amount}");
        assert_eq!(r.message, message, "{amount}");
        assert_eq!(r.details, details, "{amount}");
    }
}

#[test]
fn a_code_declared_with_details_that_arrives_with_none_is_the_catch_all() {
    let r = caught(ledger().charge(6).expect_err("an error"));
    assert_eq!(r.code, "CardDeclined");
    assert_eq!(r.message, "no details");
    assert_eq!(r.details, None);
    // `null` is none.
    let r = caught(ledger().charge(9).expect_err("an error"));
    assert_eq!(r.code, "CardDeclined");
    assert_eq!(r.message, "null details");
    assert_eq!(r.details, Some(Value::Null));
}

#[test]
fn a_code_declared_without_details_that_arrives_with_some_is_the_catch_all() {
    let r = caught(ledger().charge(7).expect_err("an error"));
    assert_eq!(r.code, "LimitExceeded");
    assert_eq!(r.message, "with details");
    assert_eq!(r.details, Some(json!({"over": 5})));
}

#[test]
fn null_details_are_none_for_a_code_declared_without_details() {
    match ledger().charge(8) {
        Err(ChargeError::LimitExceeded { message }) => assert_eq!(message, "null details"),
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_declared_code_the_method_does_not_list_is_the_catch_all() {
    // `Overdrawn` is declared in the file, but `charge` does not list it.
    let r = caught(ledger().charge(10).expect_err("an error"));
    assert_eq!(r.code, "Overdrawn");
    assert_eq!(r.message, "not for charge");
    assert_eq!(r.details, Some(json!({"balance": -1})));
    // And the other way: `CardDeclined` is not `balance`'s.
    match ledger().balance("other".to_string()) {
        Err(BalanceError::Other(RpcError::Remote(r))) => {
            assert_eq!(r.code, "CardDeclined");
            assert_eq!(r.details, Some(json!({"reason": "x", "attempts": 1})));
        }
        other => panic!("{other:?}"),
    }
    // `Other` is declared, but `balance` does not list it.
    match ledger().balance("unlisted-other".to_string()) {
        Err(BalanceError::Other(RpcError::Remote(r))) => {
            assert_eq!((r.code.as_str(), r.message.as_str()), ("Other", "nothing"));
        }
        other => panic!("{other:?}"),
    }
}

#[test]
fn errors_that_are_not_remote_arrive_in_the_catch_all_as_they_are() {
    // A call that never reaches a provider: nothing listens there.
    let port = {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind");
        listener.local_addr().expect("address").port()
    };
    let dead = client_with::<dyn Ledger>(
        ClientOptions::new().url(format!("http://127.0.0.1:{port}")),
    )
    .expect("the client");
    match dead.charge(1) {
        Err(ChargeError::Unknown(RpcError::Transport(t))) => assert!(!t.message.is_empty()),
        other => panic!("{other:?}"),
    }

    // An argument the client refuses to send.
    match ledger().charge(i64::MAX) {
        Err(ChargeError::Unknown(RpcError::Contract(c))) => assert_eq!(c.status, 0),
        other => panic!("{other:?}"),
    }

    // A transport error the provider sends is a remote error on the wire, with
    // the code it has: the caller receives it as a code it does not know.
    match ledger().charge(16) {
        Err(ChargeError::Unknown(RpcError::Remote(r))) => {
            assert_eq!(r.code, "Upstream");
            assert_eq!(r.message, "gateway down");
        }
        other => panic!("{other:?}"),
    }
    match ledger().balance("transport".to_string()) {
        Err(BalanceError::Other(RpcError::Remote(r))) => {
            assert_eq!(r.code, "Unavailable");
            assert_eq!(r.message, "the upstream is down");
        }
        other => panic!("{other:?}"),
    }
    match ledger().balance("contract".to_string()) {
        Err(BalanceError::Other(RpcError::Remote(r))) => {
            assert_eq!(r.code, "bad-argument");
        }
        other => panic!("{other:?}"),
    }

    // The provider's own failure to encode details reaches the caller as an
    // error that is not the declared one.
    match ledger().balance("huge".to_string()) {
        Err(BalanceError::Overdrawn { .. }) => panic!("details were dropped"),
        Err(BalanceError::Other(_)) => {}
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_method_with_no_result_and_one_declared_error() {
    let ledger = ledger();
    // One test sets and uses `PING_NEXT`, so no other call takes it.
    *PING_NEXT.lock().expect("lock") = Some(PingError::LimitExceeded {
        message: "ping limit".to_string(),
    });
    match ledger.ping() {
        Err(PingError::LimitExceeded { message }) => assert_eq!(message, "ping limit"),
        other => panic!("{other:?}"),
    }
    *PING_NEXT.lock().expect("lock") = Some(PingError::Rest(remote(
        "CardDeclined",
        "not ping's",
        Some(json!({"reason": "r", "attempts": 3})),
    )));
    match ledger.ping() {
        Err(PingError::Rest(RpcError::Remote(r))) => {
            assert_eq!(r.code, "CardDeclined");
            assert_eq!(r.details, Some(json!({"reason": "r", "attempts": 3})));
        }
        other => panic!("{other:?}"),
    }
    assert!(ledger.ping().is_ok());
}

// ---------------------------------------------------------------------------
// What the derive implements, without a call
// ---------------------------------------------------------------------------

#[test]
fn display_and_source() {
    let declared = ChargeError::CardDeclined {
        message: "declined, with \"quotes\"".to_string(),
        details: CardDeclinedDetails {
            reason: "r".to_string(),
            attempts: 1,
        },
    };
    assert_eq!(declared.to_string(), "declined, with \"quotes\"");
    assert!(declared.source().is_none());

    let caught = ChargeError::Unknown(remote("Fraud", "looks wrong", None));
    assert_eq!(caught.to_string(), "remote error [Fraud]: looks wrong");
    let source = caught.source().expect("the inner error");
    assert_eq!(source.to_string(), "remote error [Fraud]: looks wrong");

    // It is an `Error`: it boxes, and `?` into `Box<dyn Error>` works.
    fn fails() -> Result<(), Box<dyn std::error::Error>> {
        Err(ChargeError::LimitExceeded {
            message: "m".to_string(),
        })?;
        Ok(())
    }
    assert_eq!(fails().expect_err("an error").to_string(), "m");
}

#[test]
fn from_rpc_error_decides_the_variant() {
    let from = |code: &str, details: Option<Value>| ChargeError::from(remote(code, "m", details));
    assert!(matches!(from("LimitExceeded", None), ChargeError::LimitExceeded { .. }));
    assert!(matches!(
        from("CardDeclined", Some(json!({"reason": "r", "attempts": 1}))),
        ChargeError::CardDeclined { .. }
    ));
    assert!(matches!(from("Other", None), ChargeError::Other { .. }));
    // The wire's names are matched as they are: no case folding.
    assert!(matches!(from("other", None), ChargeError::Unknown(_)));
    assert!(matches!(from("Unknown", None), ChargeError::Unknown(_)));
    // Not a remote error: the catch-all holds it.
    let transport = RpcError::Transport(RpcTransportError::new(500, "X", "y"));
    match ChargeError::from(transport.clone()) {
        ChargeError::Unknown(inner) => assert_eq!(inner, transport),
        other => panic!("{other:?}"),
    }
}
