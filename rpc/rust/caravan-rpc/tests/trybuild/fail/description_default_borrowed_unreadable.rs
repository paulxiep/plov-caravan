// A borrowed parameter takes every default form an owned one does, and
// refuses the same: a form the check cannot read is compared with nothing, so
// a described wagon refuses it.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Filter {
    pub active: bool,
}

const ACTIVE: &Filter = &Filter { active: true };

#[wagon(description = "../descriptions/default-filter.interface.json")]
pub trait Runner: Send + Sync {
    fn run(&self, #[default = ACTIVE] filter: &Filter) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
