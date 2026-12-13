// A default belongs on a parameter after `&self`; on a described wagon's
// method or on the receiver, the macro says where it goes. A bare wagon's
// method keeps its attributes for the compiler (or an attribute macro of the
// author's) to read.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/drift.interface.json")]
pub trait Drift: Send + Sync {
    #[default = 1]
    fn count(&self, n: i64) -> Result<i64, caravan_rpc::RpcError>;
}

#[wagon]
pub trait OnReceiver: Send + Sync {
    fn run(#[default = 1] &self, n: i64) -> Result<i64, caravan_rpc::RpcError>;
}

fn main() {}
