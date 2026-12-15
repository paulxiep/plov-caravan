// A generic helper that carries the bound refuses a generated caller too.
use caravan_rpc::mount::Mount;

mod billing {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", caller);
}

fn mount<T: ?Sized + caravan_rpc::Servable + 'static>() -> Mount {
    Mount::new().interface::<T>()
}

fn main() {
    let _ = mount::<dyn billing::Billing>();
}
