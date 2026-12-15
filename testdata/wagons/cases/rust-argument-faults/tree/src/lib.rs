use caravan_rpc::wagon;

const DESCRIPTION: &str = "sample.interface.json";

#[wagon(description = DESCRIPTION)]
pub trait NotLiteral {
    fn ping(&self);
}

#[wagon(local, local)]
pub trait Twice {
    fn ping(&self);
}

#[wagon(version = "1.0.0")]
pub trait Unknown {
    fn ping(&self);
}

#[wagon(local, name = "Renamed")]
pub trait LocalNamed {
    fn ping(&self);
}

#[wagon(description = b"sample.interface.json")]
pub trait ByteString {
    fn ping(&self);
}

pub mod empty {
    caravan_rpc::include_interface!();
}

pub mod second {
    caravan_rpc::include_interface!("sample.interface.json", provider);
}

pub mod computed {
    caravan_rpc::include_interface!(concat!("sample", ".interface.json"));
}

#[cfg_attr(test, wagon(local, local))]
pub trait InCfgAttr {
    fn ping(&self);
}
