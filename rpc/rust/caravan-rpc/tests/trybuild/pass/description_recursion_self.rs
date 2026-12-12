// A described trait whose named type contains itself through a list builds,
// and a remote call carries a tree through the generated server and client.
#[path = "../support/loopback.rs"]
mod loopback;

use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, WireShape, client_with, provide, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

#[wagon(description = "../descriptions/forest.interface.json")]
pub trait Forest: Send + Sync {
    fn grow(&self, root: Node) -> Result<Node, RpcError>;
}

struct Gardener;

impl Forest for Gardener {
    fn grow(&self, mut root: Node) -> Result<Node, RpcError> {
        root.children.push(Node {
            label: "new".to_string(),
            children: Vec::new(),
        });
        Ok(root)
    }
}

fn main() {
    provide::<dyn Forest>(Arc::new(Gardener));
    let base = loopback::serve::<dyn Forest>();
    let forest = client_with::<dyn Forest>(ClientOptions::new().url(&base)).expect("the client");

    let tree = Node {
        label: "root".to_string(),
        children: vec![Node {
            label: "leaf".to_string(),
            children: Vec::new(),
        }],
    };
    let grown = forest.grow(tree.clone()).expect("a remote call");
    assert_eq!(grown.children.len(), 2);
    assert_eq!(grown.children[0], tree.children[0]);
    assert_eq!(grown.children[1].label, "new");
    assert_eq!(
        caravan_rpc::wagon_metadata("Forest").and_then(|m| m.version),
        Some("1.0.0")
    );
}
