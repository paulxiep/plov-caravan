use caravan_rpc::wagon;

#[wagon(description = "sample\q.interface.json")]
pub trait Sample {
    fn ping(&self);
}

#[wagon]
pub trait Orders {
    fn place(&self, item: String) -> String;
}
