use caravan_rpc as rpc;

#[rpc::wagon]
pub trait Aliased {
    fn run(&self);
}
