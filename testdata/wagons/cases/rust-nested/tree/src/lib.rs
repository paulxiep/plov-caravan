use caravan_rpc::wagon;

pub fn build() {
    #[wagon]
    trait Inner {
        fn ping(&self);
    }
}

pub struct Service;

impl Service {
    #[wagon]
    pub fn start(&self) {}
}

pub trait Outer {
    #[wagon]
    fn method(&self);
}

const _: () = {
    #[wagon]
    trait InConst {}
};

#[wagon]
pub struct NotATrait;

#[wagon]
pub fn not_a_trait() {}

pub fn configure() {
    #[wagon(name = "Twice", name = "Twice")]
    trait Twice {}
}
