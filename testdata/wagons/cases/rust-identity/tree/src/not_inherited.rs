use caravan_rpc::wagon;

pub mod inner {
    #[wagon]
    pub trait Inner {
        fn ping(&self);
    }
}
