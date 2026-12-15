extern crate trains as caravan_rpc;

#[caravan_rpc::wagon]
pub trait Freight {
    fn ping(&self);
}
