use caravan_rpc::wagon;

#[wagon]
pub trait Pricing {
    fn quote(&self, sku: String) -> u64;
}

pub mod rules;
