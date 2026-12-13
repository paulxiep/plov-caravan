// A described wagon's metadata says whether its crate was compiled in an
// export build: `CARAVAN_EXPORT` set to a non-empty value at that build. A
// wagon without a description is never marked. The test compares the mark
// with the variable as the compiler saw it, so it holds built either way.
use caravan_rpc::{RpcError, WireShape, wagon, wagon_metadata};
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

#[wagon]
pub trait Plain: Send + Sync {
    fn ping(&self) -> Result<String, RpcError>;
}

const EXPORT_BUILD: bool = match option_env!("CARAVAN_EXPORT") {
    Some(value) => !value.is_empty(),
    None => false,
};

fn main() {
    let described = wagon_metadata("Forest").expect("the described wagon's metadata");
    assert_eq!(described.__export_build(), EXPORT_BUILD);
    assert_eq!(described.version, Some("1.0.0"));
    let bare = wagon_metadata("Plain").expect("the bare wagon's metadata");
    assert!(!bare.__export_build());
    println!("export build: {}", described.__export_build());
}
