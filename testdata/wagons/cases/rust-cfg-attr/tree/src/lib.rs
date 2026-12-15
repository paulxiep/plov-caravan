use caravan_rpc::wagon;

#[cfg_attr(feature = "rpc", wagon)]
pub trait Search {
    fn query(&self, text: String) -> Vec<String>;
}

#[cfg_attr(unix, allow(dead_code), cfg_attr(not(test), caravan_rpc::wagon(name = "SearchIndex")))]
pub trait Index {
    fn rebuild(&self);
}

#[cfg_attr(test, allow(unused))]
pub trait Plain {
    fn run(&self);
}
