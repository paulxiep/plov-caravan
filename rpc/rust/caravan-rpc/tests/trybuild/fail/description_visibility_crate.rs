// A nested wire type must be at least as visible as the type that holds it:
// `B` is `pub(crate)` inside the `pub` wire type `A`.
use caravan_rpc::wagon;

mod shapes {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Serialize, Deserialize, WireShape)]
    pub struct A {
        name: String,
        b: Option<Box<B>>,
    }

    #[derive(Serialize, Deserialize, WireShape)]
    pub(crate) struct B {
        a: Vec<A>,
        leaf: Leaf,
        tag: String,
    }

    #[derive(Serialize, Deserialize, WireShape)]
    pub struct Leaf {
        pub weight: i64,
    }
}

#[wagon(description = "../descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: shapes::A) -> Result<shapes::A, caravan_rpc::RpcError>;
}

fn main() {}
