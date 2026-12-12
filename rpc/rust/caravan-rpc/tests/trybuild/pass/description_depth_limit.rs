// Paths counted at 30, the most a described type may nest, build and make a
// real call through the generated server handler and client. Along a path,
// each list, map and nullable level counts one and each struct entered counts
// one: a parameter and a result of thirty `HashMap` levels; a struct field
// reached from a parameter (1 + 29); a field two structs down (1 + 1 + 28);
// structs in a map of lists (2 + 1 + 27); five structs interleaved along the
// path (5 + 5 * (1 + 4)); a recursive type whose cycle holds the deep path
// (1 + 27 + 1, and 1 for the struct entered again); and an error's details
// (1 + 29). The containers are `HashMap`, the one that uses up the compiler's
// recursion limit fastest.
#[path = "../support/loopback.rs"]
mod loopback;

use std::collections::HashMap;
use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, WagonError, WireShape, client_with, provide, wagon};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};

type M1<T> = HashMap<String, T>;
type M2<T> = M1<M1<T>>;
type M4<T> = M2<M2<T>>;
type M8<T> = M4<M4<T>>;
type M16<T> = M8<M8<T>>;
type M27<T> = M16<M8<M2<M1<T>>>>;
type M28<T> = M16<M8<M4<T>>>;
type M29<T> = M16<M8<M4<M1<T>>>>;
type M30<T> = M16<M8<M4<M2<T>>>>;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Holder {
    pub field: M29<i64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Outer {
    pub inner: Inner,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Inner {
    pub field: M28<i64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Wrapped {
    pub field: M27<i64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Hop1 {
    pub next: M4<Hop2>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Hop2 {
    pub next: M4<Hop3>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Hop3 {
    pub next: M4<Hop4>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Hop4 {
    pub next: M4<Hop5>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Hop5 {
    pub field: M4<i64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Tree {
    pub label: String,
    pub next: M27<Option<Box<Tree>>>,
}

#[derive(Debug, WagonError)]
pub enum FailError {
    Deep { message: String, details: Holder },
    Other(RpcError),
}

#[wagon(description = "../descriptions/depth-30.interface.json")]
pub trait DepthLimit: Send + Sync {
    fn param(&self, value: M30<i64>) -> Result<i64, RpcError>;
    fn result(&self) -> Result<M30<i64>, RpcError>;
    fn field(&self, value: Holder) -> Result<Holder, RpcError>;
    fn nested(&self, value: Outer) -> Result<Outer, RpcError>;
    fn wrapped(&self, value: M1<Vec<Wrapped>>) -> Result<M1<Vec<Wrapped>>, RpcError>;
    fn interleaved(&self, value: M4<M1<Hop1>>) -> Result<i64, RpcError>;
    fn tree(&self, value: Tree) -> Result<Tree, RpcError>;
    fn fail(&self) -> Result<i64, FailError>;
}

/// `{"k": {"k": ... inner ... }}`, `levels` deep.
fn maps(levels: usize, inner: &str) -> String {
    format!("{}{inner}{}", "{\"k\": ".repeat(levels), "}".repeat(levels))
}

fn wire<T: DeserializeOwned>(text: &str) -> T {
    caravan_rpc::codec::from_wire_str(text).expect("a deep value")
}

fn holder() -> Holder {
    wire(&format!("{{\"field\": {}}}", maps(29, "7")))
}

fn hops() -> M4<M1<Hop1>> {
    let mut text = format!("{{\"field\": {}}}", maps(4, "7"));
    for _ in 0..4 {
        text = format!("{{\"next\": {}}}", maps(4, &text));
    }
    wire(&maps(5, &text))
}

struct Provider;

impl DepthLimit for Provider {
    fn param(&self, value: M30<i64>) -> Result<i64, RpcError> {
        assert_eq!(value, wire(&maps(30, "7")));
        Ok(1)
    }

    fn result(&self) -> Result<M30<i64>, RpcError> {
        Ok(wire(&maps(30, "7")))
    }

    fn field(&self, value: Holder) -> Result<Holder, RpcError> {
        Ok(value)
    }

    fn nested(&self, value: Outer) -> Result<Outer, RpcError> {
        Ok(value)
    }

    fn wrapped(&self, value: M1<Vec<Wrapped>>) -> Result<M1<Vec<Wrapped>>, RpcError> {
        Ok(value)
    }

    fn interleaved(&self, value: M4<M1<Hop1>>) -> Result<i64, RpcError> {
        assert_eq!(value, hops());
        Ok(1)
    }

    fn tree(&self, value: Tree) -> Result<Tree, RpcError> {
        Ok(value)
    }

    fn fail(&self) -> Result<i64, FailError> {
        Err(FailError::Deep {
            message: "too deep".to_string(),
            details: holder(),
        })
    }
}

fn main() {
    provide::<dyn DepthLimit>(Arc::new(Provider));
    let base = loopback::serve::<dyn DepthLimit>();
    let client =
        client_with::<dyn DepthLimit>(ClientOptions::new().url(&base)).expect("the client");

    assert_eq!(client.param(wire(&maps(30, "7"))).expect("param"), 1);
    assert_eq!(client.result().expect("result"), wire(&maps(30, "7")));
    assert_eq!(client.field(holder()).expect("field"), holder());
    let outer: Outer = wire(&format!("{{\"inner\": {{\"field\": {}}}}}", maps(28, "7")));
    assert_eq!(client.nested(outer.clone()).expect("nested"), outer);
    let wrapped: M1<Vec<Wrapped>> = wire(&format!("{{\"k\": [{{\"field\": {}}}]}}", maps(27, "7")));
    assert_eq!(client.wrapped(wrapped.clone()).expect("wrapped"), wrapped);
    assert_eq!(client.interleaved(hops()).expect("interleaved"), 1);
    let leaf = "{\"label\": \"b\", \"next\": {}}";
    let tree: Tree = wire(&format!(
        "{{\"label\": \"a\", \"next\": {}}}",
        maps(27, leaf)
    ));
    assert_eq!(client.tree(tree.clone()).expect("tree"), tree);
    match client.fail() {
        Err(FailError::Deep { message, details }) => {
            assert_eq!(message, "too deep");
            assert_eq!(details, holder());
        }
        other => panic!("{:?}", other.map(|_| ())),
    }
}
