use caravan_rpc::wagon;

#[wagon]
pub trait r#Ledger {
    fn total(&self) -> u64;
}

#[wagon]
pub trait Bad_Name {
    fn ping(&self);
}

#[wagon(local)]
pub trait Local_Store {
    fn ping(&self);
}

#[wagon(name = "lower")]
pub trait Named {
    fn ping(&self);
}

#[wagon(local)]
pub trait Café {
    fn ping(&self);
}
