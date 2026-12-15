use caravan_rpc::wagon;

#[wagon]
pub trait Before {
    fn ping(&self);
}

pub const NOTE: &str = "never closed;
