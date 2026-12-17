//! The limit on values the README states, through a real described wagon: a
//! message nests at most 256 arrays and objects, its envelope included. So an
//! argument and an error's details nest at most 254, and a result 255. One
//! level more is refused by the side that would send it.
//!
//! The recursive `Node` lets one type hold a value of any depth while its
//! described path stays well inside the depth limit on types.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;

use std::sync::{Arc, OnceLock};

use caravan_rpc::{ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub kids: Option<Vec<Node>>,
}

#[derive(Debug, WagonError)]
pub enum NestError {
    Deep { message: String, details: Node },
    Other(RpcError),
}

#[wagon(description = "trybuild/descriptions/nesting.interface.json")]
pub trait Nesting: Send + Sync {
    fn echo(&self, node: Node) -> Result<(), NestError>;
    fn make(&self, depth: i64, fail: bool) -> Result<Node, NestError>;
}

/// A value nested `depth` arrays or objects deep: objects and lists in turn,
/// the innermost an object whose list is `null` (an odd depth) or empty (an
/// even one).
fn nested(depth: usize) -> Node {
    let (mut node, mut levels) = if depth % 2 == 1 {
        (Node { kids: None }, 1)
    } else {
        (
            Node {
                kids: Some(Vec::new()),
            },
            2,
        )
    };
    while levels < depth {
        node = Node {
            kids: Some(vec![node]),
        };
        levels += 2;
    }
    node
}

/// How many arrays or objects deep `text` nests.
fn depth_of(text: &str) -> usize {
    let (mut depth, mut most, mut in_string, mut escaped) = (0usize, 0usize, false, false);
    for c in text.chars() {
        match (in_string, escaped, c) {
            (true, true, _) => escaped = false,
            (true, false, '\\') => escaped = true,
            (true, false, '"') => in_string = false,
            (true, false, _) => {}
            (false, _, '"') => in_string = true,
            (false, _, '[' | '{') => {
                depth += 1;
                most = most.max(depth);
            }
            (false, _, ']' | '}') => depth -= 1,
            _ => {}
        }
    }
    most
}

const TOO_DEEP: &str = "more than 256 arrays and objects are open at once";

struct Provider;

impl Nesting for Provider {
    fn echo(&self, _node: Node) -> Result<(), NestError> {
        Ok(())
    }

    fn make(&self, depth: i64, fail: bool) -> Result<Node, NestError> {
        let node = nested(depth as usize);
        if fail {
            Err(NestError::Deep {
                message: "deep".to_string(),
                details: node,
            })
        } else {
            Ok(node)
        }
    }
}

fn client() -> Arc<dyn Nesting> {
    static BASE: OnceLock<String> = OnceLock::new();
    let base = BASE.get_or_init(|| {
        provide::<dyn Nesting>(Arc::new(Provider));
        loopback::serve::<dyn Nesting>()
    });
    client_with::<dyn Nesting>(ClientOptions::new().url(base)).expect("the client")
}

#[test]
fn the_values_are_as_deep_as_they_say() {
    for depth in [1, 2, 3, 254, 255, 256] {
        let text = serde_json::to_string(&nested(depth)).unwrap();
        assert_eq!(depth_of(&text), depth);
    }
}

#[test]
fn an_argument_nests_254_deep_and_not_255() {
    let client = client();
    assert!(matches!(client.echo(nested(254)), Ok(())));
    match client.echo(nested(255)) {
        Err(NestError::Other(RpcError::Contract(e))) => {
            assert_eq!((e.status, e.code.as_str()), (0, "bad-argument"), "{e:?}");
            assert_eq!(e.message, TOO_DEEP, "{e:?}");
        }
        other => panic!("an argument 255 deep: {other:?}"),
    }
}

#[test]
fn a_result_nests_255_deep_and_not_256() {
    let client = client();
    assert_eq!(client.make(255, false).expect("255 deep"), nested(255));
    match client.make(256, false) {
        Err(NestError::Other(RpcError::Transport(e))) => {
            assert_eq!((e.status, e.code.as_str()), (500, "internal"), "{e:?}");
            assert_eq!(e.message, format!("the result cannot be sent: {TOO_DEEP}"));
        }
        other => panic!("a result 256 deep: {:?}", other.map(|_| ())),
    }
}

#[test]
fn error_details_nest_254_deep_and_not_255() {
    let client = client();
    match client.make(254, true) {
        Err(NestError::Deep { message, details }) => {
            assert_eq!(message, "deep");
            assert_eq!(details, nested(254));
        }
        other => panic!("details 254 deep: {:?}", other.map(|_| ())),
    }
    match client.make(255, true) {
        Err(NestError::Other(RpcError::Transport(e))) => {
            assert_eq!((e.status, e.code.as_str()), (500, "internal"), "{e:?}");
            assert_eq!(e.message, format!("the error cannot be sent: {TOO_DEEP}"));
        }
        other => panic!("details 255 deep: {:?}", other.map(|_| ())),
    }
}
