use caravan_rpc::wagon;

macro_rules! declare {
    ($name:ident) => {
        #[wagon]
        pub trait $name {
            fn ping(&self);
        }
    };
}

declare!(Generated);

macro_rules! generate {
    () => {
        caravan_rpc::include_interface!("sample.interface.json");
    };
}

pub mod generated {
    generate!();
}
