//! The limit on values the README states, through a real described wagon: a
//! value nested 128 arrays or objects deep is refused when it is decoded, as
//! an argument, as a result and as error details; 127 is accepted. Encoding
//! has no such limit, so the provider and the client send the deep values.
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
    for depth in [1, 2, 3, 127, 128] {
        let text = serde_json::to_string(&nested(depth)).unwrap();
        assert_eq!(depth_of(&text), depth);
    }
}

#[test]
fn an_argument_nested_128_deep_is_refused_and_127_is_accepted() {
    let client = client();
    assert!(matches!(client.echo(nested(127)), Ok(())));
    match client.echo(nested(128)) {
        Err(NestError::Other(RpcError::Contract(e))) => {
            assert_eq!((e.status, e.code.as_str()), (400, "bad-argument"), "{e:?}");
            assert!(e.message.contains("recursion limit exceeded"), "{e:?}");
        }
        other => panic!("an argument 128 deep: {other:?}"),
    }
}

#[test]
fn a_result_nested_128_deep_is_refused_and_127_is_accepted() {
    let client = client();
    assert_eq!(client.make(127, false).expect("127 deep"), nested(127));
    match client.make(128, false) {
        Err(NestError::Other(RpcError::Transport(e))) => {
            assert!(e.message.starts_with("recursion limit exceeded"), "{e:?}");
        }
        other => panic!("a result 128 deep: {:?}", other.map(|_| ())),
    }
}

#[test]
fn error_details_nested_128_deep_are_refused_and_127_are_accepted() {
    let client = client();
    match client.make(127, true) {
        Err(NestError::Deep { message, details }) => {
            assert_eq!(message, "deep");
            assert_eq!(details, nested(127));
        }
        other => panic!("details 127 deep: {:?}", other.map(|_| ())),
    }
    // Details too deep to decode at all fail the call's response, before any
    // declared error is matched.
    match client.make(128, true) {
        Err(NestError::Other(RpcError::Transport(e))) => {
            assert!(
                e.message
                    .starts_with("invalid error.details: recursion limit exceeded"),
                "{e:?}"
            );
        }
        other => panic!("details 128 deep: {:?}", other.map(|_| ())),
    }
}
