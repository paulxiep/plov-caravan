use caravan_rpc::wagon;

#[wagon(description = "sample.interface.json", name = "Billing")]
pub trait Sample {
    fn ping(&self);
}
