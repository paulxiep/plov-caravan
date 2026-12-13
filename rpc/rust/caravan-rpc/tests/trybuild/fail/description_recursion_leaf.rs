// A type no signature names drifts: `Leaf` is reached only as A -> B -> Leaf,
// and its `weight` is an integer in the file and a string here.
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
            pub tag: String,
        }

        #[derive(Serialize, Deserialize, WireShape)]
        pub struct Leaf {
            pub weight: String,
        }
    }
}

#[wagon(description = "../descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: shapes::A) -> Result<shapes::A, RpcError>;
}

fn main() {}
