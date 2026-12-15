use caravan_rpc::wagon;

#[wagon(description = "Sample.INTERFACE.JSON")]
pub trait Sample {
    fn ping(&self);
}
