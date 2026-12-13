// A struct default with a field the struct does not have is told so, as an
// export would tell it, rather than only that it differs from the file's.
use caravan_rpc::{WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, WireShape)]
pub struct Filter {
    pub active: bool,
}

#[wagon(description = "../descriptions/default-filter.interface.json")]
pub trait Runner: Send + Sync {
    fn run(
        &self,
        #[default(json = "{\"active\":true,\"zzz\":1}")] filter: Filter,
    ) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
