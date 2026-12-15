use caravan_rpc::wagon;

#[wagon]
pub trait Discounts {
    fn percent(&self, code: String) -> u8;
}
