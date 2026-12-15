use caravan_rpc::wagon;

#[wagon]
pub trait Before {
    fn ping(&self);
}
}
