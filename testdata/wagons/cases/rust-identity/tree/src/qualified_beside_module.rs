mod caravan_rpc {
    pub use ::caravan_rpc::wagon;
}

#[caravan_rpc::wagon]
pub trait Qualified {
    fn ping(&self);
}
