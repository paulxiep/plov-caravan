//! An application crate built on the Rust SDK from outside its workspace.
//!
//! * `Orchard` is described by hand: the trait and the types in the private
//!   module `shapes` are compared with `orchard.interface.json` at every build.
//! * `tally` is generated from a provider's description with
//!   `include_interface!`; this crate implements the generated trait and calls
//!   it through the generated client.
//! * `Bell` is a wagon with no description; `Cache`, an interface that stays
//!   in its process, is an ordinary trait, not a wagon.
//!
//! The binaries in `src/bin` serve, call, mount and print what is registered.

use std::sync::Arc;

use caravan_rpc::{ClientOptions, RpcError, WagonError, client_with, codec, provide, wagon};

mod shapes;

/// The code generated from the provider's description of `Tally`.
pub mod tally {
    caravan_rpc::include_interface!("tally.interface.json");
}

#[derive(Debug, WagonError)]
pub enum GrowError {
    TooDeep {
        message: String,
        details: shapes::Limit,
    },
    Other(RpcError),
}

#[wagon(description = "orchard.interface.json")]
pub trait Orchard: Send + Sync {
    fn grow(&self, label: String, #[default = 2] depth: i64) -> Result<shapes::Node, GrowError>;
    fn roster(&self, team: shapes::Team) -> Result<shapes::Team, RpcError>;
}

/// A wagon with no description.
#[wagon]
pub trait Bell: Send + Sync {
    fn ring(&self) -> Result<(), RpcError>;
}

/// An interface that stays in its process: an ordinary trait.
pub trait Cache: Send + Sync {
    fn size(&self) -> usize;
}

/// The deepest tree `Orchard::grow` builds.
const MAX_DEPTH: i64 = 4;

/// The team `call_orchard` sends, in its wire form.
const TEAM: &str = r#"{"name":"core","lead":{"handle":"ada","teams":[{"name":"infra","lead":null}],"badge":{"level":2}}}"#;

struct Grove;

impl Orchard for Grove {
    fn grow(&self, label: String, depth: i64) -> Result<shapes::Node, GrowError> {
        if depth > MAX_DEPTH {
            return Err(GrowError::TooDeep {
                message: format!("{depth} levels is too deep"),
                details: shapes::Limit {
                    max_depth: MAX_DEPTH,
                },
            });
        }
        let mut node = shapes::Node {
            label: format!("{label}{depth}"),
            children: Vec::new(),
        };
        for level in (1..depth).rev() {
            node = shapes::Node {
                label: format!("{label}{level}"),
                children: vec![node],
            };
        }
        Ok(node)
    }

    fn roster(&self, team: shapes::Team) -> Result<shapes::Team, RpcError> {
        Ok(team)
    }
}

struct Counter;

#[async_trait::async_trait]
impl tally::Tally for Counter {
    async fn stock(&self, _item: String) -> Result<i64, RpcError> {
        Ok(3)
    }

    async fn take(&self, item: String, count: i64) -> Result<i64, tally::TakeError> {
        let available = 3;
        if count > available {
            return Err(tally::TakeError::Insufficient {
                message: format!("only {available} {item} left"),
                details: tally::Shortfall { available, item },
            });
        }
        Ok(available - count)
    }
}

/// Register this process's providers of `Orchard` and `Tally`.
pub fn provide_all() {
    provide::<dyn Orchard>(Arc::new(Grove));
    provide::<dyn tally::Tally>(Arc::new(Counter));
}

/// One line for an error a call returned.
fn failure(error: &RpcError) -> String {
    match error {
        RpcError::Contract(contract) => format!(
            "contract {} {}: {}",
            contract.status, contract.code, contract.message
        ),
        RpcError::Remote(remote) => format!("remote {}: {}", remote.code, remote.message),
        other => format!("other: {other}"),
    }
}

/// The depth of `node`'s first branch, and its labels.
fn branch(node: &shapes::Node) -> String {
    let mut labels = vec![node.label.clone()];
    let mut at = node;
    while let Some(child) = at.children.first() {
        labels.push(child.label.clone());
        at = child;
    }
    labels.join(">")
}

/// Call `Orchard` at `url` with the blocking client and print one line per
/// call. Returns whether every call gave the expected answer.
pub fn call_orchard(url: &str) -> bool {
    let orchard = client_with::<dyn Orchard>(ClientOptions::new().url(url))
        .expect("an explicit address builds a client");
    let mut fine = true;

    match orchard.grow("n".to_string(), 3) {
        Ok(node) => {
            println!("orchard grow: ok {}", branch(&node));
            fine &= branch(&node) == "n1>n2>n3";
        }
        Err(GrowError::Other(e)) => {
            println!("orchard grow: {}", failure(&e));
            fine = false;
        }
        Err(e) => {
            println!("orchard grow: unexpected {e:?}");
            fine = false;
        }
    }

    match orchard.grow("n".to_string(), 9) {
        Err(GrowError::TooDeep { message, details }) => {
            println!("orchard grow 9: TooDeep {message} (max_depth {})", details.max_depth);
            fine &= details.max_depth == MAX_DEPTH;
        }
        Err(GrowError::Other(e)) => {
            println!("orchard grow 9: {}", failure(&e));
            fine = false;
        }
        Ok(node) => {
            println!("orchard grow 9: unexpected ok {}", branch(&node));
            fine = false;
        }
    }

    // A team whose lead belongs to another team, which has no lead. It is
    // read from its wire form, so this code names no field of `Member` or
    // `Badge`.
    let team: shapes::Team = codec::from_wire_str(TEAM).expect("the team decodes");
    match orchard.roster(team.clone()) {
        Ok(back) => {
            let text = codec::to_wire_value(&back).expect("the team encodes");
            println!("orchard roster: ok {text}");
            fine &= back == team;
        }
        Err(e) => {
            println!("orchard roster: {}", failure(&e));
            fine = false;
        }
    }
    fine
}

/// Call `Tally` at `url` through the generated client and print one line per
/// call. Returns whether every call gave the expected answer.
pub async fn call_tally(url: &str) -> bool {
    let mut fine = true;

    // The generated wire client's call builder leaves `count` out; the
    // provider applies the description's default, 1.
    let wire = client_with::<tally::TallyHttpClient>(ClientOptions::new().url(url))
        .expect("an explicit address builds a client");
    match wire.take_call("pears".to_string()).send().await {
        Ok(left) => {
            println!("tally take (count left out): ok {left} left");
            fine &= left == 2;
        }
        Err(tally::TakeError::Other(e)) => {
            println!("tally take (count left out): {}", failure(&e));
            fine = false;
        }
        Err(e) => {
            println!("tally take (count left out): unexpected {e:?}");
            fine = false;
        }
    }

    let api = client_with::<dyn tally::Tally>(ClientOptions::new().url(url))
        .expect("an explicit address builds a client");
    match api.stock("plums".to_string()).await {
        Ok(count) => {
            println!("tally stock: ok {count}");
            fine &= count == 3;
        }
        Err(e) => {
            println!("tally stock: {}", failure(&e));
            fine = false;
        }
    }

    match api.take("plums".to_string(), 5).await {
        Err(tally::TakeError::Insufficient { message, details }) => {
            println!(
                "tally take 5: Insufficient {message} (available {} {})",
                details.available, details.item
            );
            fine &= details == tally::Shortfall {
                available: 3,
                item: "plums".to_string(),
            };
        }
        Err(tally::TakeError::Other(e)) => {
            println!("tally take 5: {}", failure(&e));
            fine = false;
        }
        Ok(left) => {
            println!("tally take 5: unexpected ok {left}");
            fine = false;
        }
    }
    fine
}
