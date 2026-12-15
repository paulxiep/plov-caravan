use caravan_rpc::*;

mod caravan_rpc {
    pub use ::caravan_rpc::wagon;
}

#[wagon]
pub trait Globbed {
    fn ping(&self);
}
