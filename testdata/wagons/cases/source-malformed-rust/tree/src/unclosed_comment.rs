use caravan_rpc::wagon;

#[wagon]
pub trait Before {
    fn ping(&self);
}

/* never closed

#[wagon]
pub trait After {}
