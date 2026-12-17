//! A wagon with no description: what one struct accepts as an argument and as
//! a declared error's details.
//!
//! An argument of a bare wagon is decoded by Serde alone, so a missing
//! `Option` field is `None`. A declared error's details are decoded by
//! `#[derive(WagonError)]`, which cannot tell whether the wagon that returns
//! the enum is described: it decodes them with the presence graph the type's
//! `#[derive(WireShape)]` states, where an `Option` field without
//! `#[serde(default)]` is required (present, as a value or `null`). Details
//! that leave such a field out do not decode, and the error arrives in the
//! catch-all with its code, message and raw details; a field marked
//! `#[serde(default)]` may be left out of both.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;
mod support;

use std::sync::{Arc, OnceLock};

use caravan_rpc::{
    ClientOptions, RpcError, RpcRemoteError, WagonError, WireShape, client_with, provide, wagon,
};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Note {
    pub text: String,
    pub tag: Option<String>,
    #[serde(default)]
    pub mood: Option<String>,
}

#[derive(Debug, WagonError)]
pub enum PostError {
    Rejected { message: String, details: Note },
    Other(RpcError),
}

#[wagon]
pub trait Inbox: Send + Sync {
    /// The note as it was decoded.
    fn post(&self, note: Note) -> Result<Note, PostError>;
    /// Fails with `Rejected` and `details` as they are.
    fn reject(&self, details: Value) -> Result<(), PostError>;
}

struct Provider;

impl Inbox for Provider {
    fn post(&self, note: Note) -> Result<Note, PostError> {
        Ok(note)
    }

    fn reject(&self, details: Value) -> Result<(), PostError> {
        // The catch-all sends the error it holds, so the details go out
        // exactly as given.
        Err(PostError::Other(RpcError::Remote(
            RpcRemoteError::with_details("Rejected", "no", details),
        )))
    }
}

fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        provide::<dyn Inbox>(Arc::new(Provider));
        loopback::serve::<dyn Inbox>()
    })
}

/// A raw call of `post` with `note`: the status and the body.
fn post(note: Value) -> (u16, Value) {
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/Inbox/post", base()))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Inbox")
        .body(json!({ "args": { "note": note } }).to_string())
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    (status, support::answer(status, &response.bytes().expect("a body")))
}

#[test]
fn an_argument_may_leave_out_any_option_field() {
    let (status, body) = post(json!({ "text": "t" }));
    assert_eq!(status, 200, "{body}");
    assert_eq!(
        body,
        json!({ "ok": true, "result": { "text": "t", "tag": null, "mood": null } })
    );
}

#[test]
fn details_may_leave_out_only_a_field_with_a_serde_default() {
    let client = client_with::<dyn Inbox>(ClientOptions::new().url(base())).expect("the client");
    // Every field present, or only the one with a Serde default left out:
    // the declared error.
    for details in [
        json!({ "text": "t", "tag": null, "mood": null }),
        json!({ "text": "t", "tag": null }),
    ] {
        match client.reject(details.clone()) {
            Err(PostError::Rejected {
                message,
                details: note,
            }) => {
                assert_eq!(message, "no");
                assert_eq!(note.tag, None, "{details}");
            }
            other => panic!("{details}: {other:?}"),
        }
    }
    // `tag` left out, which an argument may do: the catch-all, with the
    // details as they came.
    match client.reject(json!({ "text": "t" })) {
        Err(PostError::Other(RpcError::Remote(e))) => {
            assert_eq!(e.code, "Rejected");
            assert_eq!(e.details, Some(json!({ "text": "t" })));
        }
        other => panic!("tag left out: {other:?}"),
    }
}
