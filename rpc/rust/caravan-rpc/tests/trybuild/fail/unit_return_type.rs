use caravan_rpc::wagon;

#[wagon]
pub trait BadUnitReturn: Send + Sync {
    fn ping(&self);
}

fn main() {}
