// `#[wagon(identity)]`, the old alias of `local`, is retired.
use caravan_rpc::wagon;

#[wagon(identity)]
pub trait LegacyLocal: Send + Sync {
    fn count(&self) -> usize;
}

fn main() {}
