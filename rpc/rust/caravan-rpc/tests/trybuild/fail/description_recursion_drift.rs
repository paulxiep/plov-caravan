// A field of a type inside the cycle drifts from the description: `B.tag` is
// a string in the file and an integer here. `B` is reached only through `A`.
use caravan_rpc::{RpcError, wagon};

mod shapes {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Serialize, Deserialize, WireShape)]
    pub struct A {
        name: String,
        b: Option<Box<inner::B>>,
    }

    mod inner {
        use caravan_rpc::WireShape;
        use serde::{Deserialize, Serialize};

        #[derive(Serialize, Deserialize, WireShape)]
        pub struct B {
            pub a: Vec<super::A>,
            pub leaf: Leaf,
            pub tag: i64,
        }

        #[derive(Serialize, Deserialize, WireShape)]
        pub struct Leaf {
            pub weight: i64,
        }
    }
}

#[wagon(description = "../descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: shapes::A) -> Result<shapes::A, RpcError>;
}

fn main() {}
