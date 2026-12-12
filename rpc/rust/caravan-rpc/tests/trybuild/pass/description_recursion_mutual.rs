// Two named types that refer to each other build, and a third reached only
// through them is checked too. The signature names `shapes::A`; `B` and `Leaf`
// live in a private module and are not imported beside the wagon.
use caravan_rpc::{RpcError, wagon};

mod shapes {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct A {
        name: String,
        b: Option<Box<inner::B>>,
    }

    mod inner {
        use caravan_rpc::WireShape;
        use serde::{Deserialize, Serialize};

        #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
        pub struct B {
            pub a: Vec<super::A>,
            pub leaf: Leaf,
            pub tag: String,
        }

        #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
        pub struct Leaf {
            pub weight: i64,
        }
    }

    /// `A` holding a `B` that holds an `A` again.
    pub fn sample() -> A {
        let inner = A {
            name: "inner".to_string(),
            b: None,
        };
        A {
            name: "outer".to_string(),
            b: Some(Box::new(inner::B {
                a: vec![inner],
                leaf: inner::Leaf { weight: 3 },
                tag: "t".to_string(),
            })),
        }
    }
}

#[wagon(description = "../descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: shapes::A) -> Result<shapes::A, RpcError>;
}

fn main() {
    let value = shapes::sample();
    let wire = caravan_rpc::codec::to_wire_value(&value).expect("encode");
    let text = serde_json::to_string(&wire).expect("text");
    let back: shapes::A = caravan_rpc::codec::from_wire_str(&text).expect("decode");
    assert_eq!(back, value);
}
