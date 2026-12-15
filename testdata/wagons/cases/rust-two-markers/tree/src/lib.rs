use caravan_rpc::wagon;

#[wagon]
#[caravan_rpc::wagon]
pub trait Same {
    fn ping(&self);
}

#[wagon]
#[cfg_attr(test, wagon(description = "sample.interface.json"))]
pub trait Different {
    fn ping(&self);
}

#[cfg_attr(all(), cfg_attr(all(), wagon(name = "Renamed")))]
#[cfg_attr(any(), wagon)]
pub trait Nested {
    fn ping(&self);
}
