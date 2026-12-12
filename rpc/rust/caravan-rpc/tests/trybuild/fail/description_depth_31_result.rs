// A result nesting 31 levels: the description is valid, and the macro
// refuses to bind it, naming the method and the result, before rustc
// evaluates the type. Every type the trait names is defined, so the refusal
// is the only error.
use std::collections::HashMap;

use caravan_rpc::wagon;

type M1<T> = HashMap<String, T>;
type M2<T> = M1<M1<T>>;
type M4<T> = M2<M2<T>>;
type M8<T> = M4<M4<T>>;
type M16<T> = M8<M8<T>>;
type Deep = M16<M8<M4<M2<M1<i64>>>>>;

#[wagon(description = "../descriptions/depth-31-result.interface.json")]
pub trait DeepResult: Send + Sync {
    fn give(&self) -> Result<Deep, caravan_rpc::RpcError>;
}

fn main() {}
