// A trait written with #[wagon] declares its interface; a caller is generated.
use caravan_rpc::wagon;

#[wagon(caller)]
pub trait Billing: Send + Sync {
    fn charge(&self, amount: i64) -> Result<i64, caravan_rpc::RpcError>;
}

fn main() {}
