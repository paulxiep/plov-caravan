// A declared error whose details struct holds a field of 30 levels: the path
// from the details counts 31. The macro refuses to bind it, naming the
// error's details and the field, before rustc evaluates the type. Every type
// the trait names is defined, so the refusal is the only error.
use std::collections::HashMap;

use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

type M1<T> = HashMap<String, T>;
type M2<T> = M1<M1<T>>;
type M4<T> = M2<M2<T>>;
type M8<T> = M4<M4<T>>;
type M16<T> = M8<M8<T>>;
type M30<T> = M16<M8<M4<M2<T>>>>;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Details {
    pub field: M30<i64>,
}

#[derive(Debug, WagonError)]
pub enum DeepError {
    Deep { message: String, details: Details },
    Other(RpcError),
}

#[wagon(description = "../descriptions/depth-31-details.interface.json")]
pub trait DeepDetails: Send + Sync {
    fn fail(&self) -> Result<i64, DeepError>;
}

fn main() {}
