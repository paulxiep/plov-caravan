use caravan_rpc::wagon;

#[wagon(local)]
pub trait Cache {
    fn ping(&self);
}

#[wagon(identity)]
pub trait Clock {
    fn ping(&self);
}

#[wagon(local = true)]
pub trait WithValue {
    fn ping(&self);
}

#[cfg_attr(test, wagon(local))]
pub trait InCfgAttr {
    fn ping(&self);
}

#[wagon]
#[wagon(local)]
pub trait Stacked {
    fn ping(&self);
}

#[wagon(identity, color)]
pub trait RetiredFirst {
    fn ping(&self);
}

#[wagon(color, identity)]
pub trait UnknownFirst {
    fn ping(&self);
}

#[wagon(local, name = "Renamed")]
pub trait Named {
    fn ping(&self);
}

pub fn build() {
    #[wagon(local)]
    trait Inner {}
}
