// The back edge of the cycle points at a different type: in the file `B.a`
// is a list of `A`; here it is a list of `Leaf`.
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
            pub a: Vec<Leaf>,
            pub leaf: Leaf,
            pub tag: String,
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
