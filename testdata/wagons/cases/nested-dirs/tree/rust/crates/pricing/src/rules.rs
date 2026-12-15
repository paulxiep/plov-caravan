use caravan_rpc::wagon;

pub mod discounts;

#[wagon]
pub trait RuleSet {
    fn apply(&self, cents: u64) -> u64;
}
