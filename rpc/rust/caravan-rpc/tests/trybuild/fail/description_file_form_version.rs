// A description exported at 2.0.0 and then indented by four spaces: the build
// names the formatters, which refuse any other fault, and the export given
// no version, which writes the code's description at the file's 2.0.0; it
// gives no version of its own.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

#[wagon(description = "../descriptions/forest-reindented.interface.json")]
pub trait Forest: Send + Sync {
    fn grow(&self, root: Node) -> Result<Node, caravan_rpc::RpcError>;
}

fn main() {}
