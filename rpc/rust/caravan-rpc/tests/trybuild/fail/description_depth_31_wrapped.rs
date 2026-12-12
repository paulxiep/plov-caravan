// A struct inside a map of lists, with a field of 28 levels: the path counts
// 31, the map, the list, the struct and its field, although no one type in
// the file nests more than 28. The macro refuses to bind it, naming the
// parameter and the field, before rustc evaluates the type. Every type the
// trait names is defined, so the refusal is the only error.
use std::collections::HashMap;

use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

type M1<T> = HashMap<String, T>;
type M2<T> = M1<M1<T>>;
type M4<T> = M2<M2<T>>;
type M8<T> = M4<M4<T>>;
type M16<T> = M8<M8<T>>;
type M28<T> = M16<M8<M4<T>>>;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Wrapped {
    pub field: M28<i64>,
}

#[wagon(description = "../descriptions/depth-31-wrapped.interface.json")]
pub trait DeepWrapped: Send + Sync {
    fn hold(&self, value: HashMap<String, Vec<Wrapped>>) -> Result<i64, caravan_rpc::RpcError>;
}

fn main() {}
