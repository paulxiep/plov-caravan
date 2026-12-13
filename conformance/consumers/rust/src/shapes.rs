//! The wire types of `Orchard`. This module is private, and the wagon's
//! signatures name its types by path (`shapes::Node`); `Member` and `Badge`
//! live one module further in and are reached only through other types.

use caravan_rpc::WireShape;
use serde::{Deserialize, Serialize};

/// A tree: a node holds a list of nodes.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub label: String,
    pub children: Vec<Node>,
}

/// A team and its members refer to each other.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Team {
    pub name: String,
    pub lead: Option<Box<inner::Member>>,
}

/// The details of the declared error `TooDeep`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Limit {
    pub max_depth: i64,
}

mod inner {
    use caravan_rpc::WireShape;
    use serde::{Deserialize, Serialize};

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Member {
        pub handle: String,
        pub teams: Vec<super::Team>,
        pub badge: Badge,
    }

    /// No signature names this type: it is reached through `Member` only.
    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Badge {
        pub level: i64,
    }
}
