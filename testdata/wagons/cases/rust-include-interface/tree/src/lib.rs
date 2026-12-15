pub mod generated;

pub mod billing {
    caravan_rpc::include_interface!("sample.interface.json");
}

pub mod billing_trailing {
    use caravan_rpc::include_interface;

    include_interface!("sample.interface.json",);
}

pub mod billing_brackets {
    ::caravan_rpc::include_interface!["sample.interface.json"];
}

pub mod billing_braces {
    caravan_rpc::include_interface! {
        "sample.interface.json"
    }
}

pub mod billing_client {
    caravan_rpc::include_interface!("sample.interface.json", caller);
}

pub mod billing_client_trailing {
    use caravan_rpc::include_interface;

    include_interface!("sample.interface.json", caller,);
}
