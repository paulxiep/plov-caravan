use caravan_rpc::wagon;

/// Places orders.
#[wagon]
pub trait Orders: Send + Sync {
    fn place(&self, item: String) -> String;
}

#[caravan_rpc::wagon(local)]
pub trait cache_store: Send + Sync {
    fn get(&self, key: String) -> Option<String>;
}

#[::caravan_rpc::wagon(identity)]
trait Clock {
    fn now(&self) -> u64;
}

#[wagon(name = "Billing")]
#[allow(dead_code)]
/// Charges cards.
pub(crate) trait BillingApi {
    fn charge(&self, cents: u64);
}

#[wagon(description = r"sample.interface.json")]
pub trait Sample {
    fn ping(&self);
}

pub mod admin {
    use caravan_rpc::wagon;

    #[wagon]
    pub trait Admin {
        fn reset(&self);
    }
}
