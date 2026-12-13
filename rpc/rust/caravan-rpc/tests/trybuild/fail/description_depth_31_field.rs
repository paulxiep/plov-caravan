// A parameter whose struct holds a field of 30 levels: the path counts 31,
// the struct and its field. The description is valid, and the macro refuses
// to bind it, naming the parameter and the field the path goes through,
// before rustc evaluates the type. Every type the trait names is defined, so
// the refusal is the only error.
use std::collections::HashMap;

use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

type M1<T> = HashMap<String, T>;
type M2<T> = M1<M1<T>>;
type M4<T> = M2<M2<T>>;
type M8<T> = M4<M4<T>>;
type M16<T> = M8<M8<T>>;
type M30<T> = M16<M8<M4<M2<T>>>>;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Holder {
    pub field: M30<i64>,
}

#[wagon(description = "../descriptions/depth-31-field.interface.json")]
pub trait DeepField: Send + Sync {
    fn hold(&self, value: Holder) -> Result<Holder, caravan_rpc::RpcError>;
}

fn main() {}
