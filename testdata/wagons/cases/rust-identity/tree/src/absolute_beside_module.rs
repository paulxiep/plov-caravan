use ::caravan_rpc::wagon;

mod caravan_rpc {}

#[wagon]
pub trait Absolute {
    fn ping(&self);
}
