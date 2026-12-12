// The catch-all is found by how its field is written: `RpcError`, or a path
// ending in it. Through a type alias it is not seen, and the variant could
// be the catch-all or a declared error, so the derive states what each is
// and advises neither.
use caravan_rpc::WagonError;

pub type Rpc = caravan_rpc::RpcError;

#[derive(Debug, WagonError)]
pub enum ChargeError {
    CardDeclined { message: String },
    Other(Rpc),
}

fn main() {}
