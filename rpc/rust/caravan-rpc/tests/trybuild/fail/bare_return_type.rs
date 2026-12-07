use caravan_rpc::wagon;

#[wagon]
pub trait BadBareReturn: Send + Sync {
    fn dimension(&self) -> usize;
}

fn main() {}
