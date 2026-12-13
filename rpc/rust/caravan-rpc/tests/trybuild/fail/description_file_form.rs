// A description that is valid JSON but not in the accepted byte form (two
// spaces where a newline belongs): the build names the place, shows what the
// accepted form has there, and names the formatters, which refuse any other
// fault, and the export given no version, which keeps the file's version.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

#[wagon(description = "../descriptions/forest-layout.interface.json")]
pub trait Forest: Send + Sync {
    fn grow(&self, root: Node) -> Result<Node, caravan_rpc::RpcError>;
}

fn main() {}
