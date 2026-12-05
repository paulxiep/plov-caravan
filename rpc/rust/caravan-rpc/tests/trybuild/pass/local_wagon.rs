use caravan_rpc::wagon;

#[wagon(local)]
pub trait LocalCache: Send + Sync {
    fn lookup(&self, key: &str) -> &str;
    fn clear(&self);
}

#[wagon(identity)]
pub trait LegacyLocal: Send + Sync {
    fn count(&self) -> usize;
}

fn main() {}
