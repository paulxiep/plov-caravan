// A nested wire type must be visible to the wagon's check: `Leaf` is private
// to the module `inner`, and the wagon is declared elsewhere.
use caravan_rpc::wagon;

mod shapes {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Serialize, Deserialize, WireShape)]
    pub struct A {
        name: String,
        b: Option<Box<inner::B>>,
    }

    pub mod inner {
        use caravan_rpc::WireShape;
        use serde::{Deserialize, Serialize};

        #[derive(Serialize, Deserialize, WireShape)]
        pub struct B {
            a: Vec<super::A>,
            leaf: Leaf,
            tag: String,
        }

        #[derive(Serialize, Deserialize, WireShape)]
        struct Leaf {
            weight: i64,
        }
    }
}

#[wagon(description = "../descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: shapes::A) -> Result<shapes::A, caravan_rpc::RpcError>;
}

fn main() {}
