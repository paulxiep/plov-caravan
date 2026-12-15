use caravan_rpc::wagon;

mod caravan_rpc {
    pub use ::caravan_rpc::wagon;
}

#[wagon]
pub trait Shadowed {
    fn ping(&self);
}
