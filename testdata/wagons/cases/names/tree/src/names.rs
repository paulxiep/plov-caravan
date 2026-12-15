use caravan_rpc::wagon;

#[wagon]
pub trait r#Ledger {
    fn total(&self) -> u64;
}

#[wagon]
pub trait Bad_Name {
    fn ping(&self);
}

#[wagon(name = "Store")]
pub trait Store_Impl {
    fn ping(&self);
}

#[wagon(name = "lower")]
pub trait Named {
    fn ping(&self);
}

#[wagon]
pub trait Café {
    fn ping(&self);
}
