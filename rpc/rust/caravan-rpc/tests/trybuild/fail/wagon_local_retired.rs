// `#[wagon(local)]` is retired.
use caravan_rpc::wagon;

#[wagon(local)]
pub trait LocalCache: Send + Sync {
    fn lookup(&self, key: &str) -> &str;
}

fn main() {}
