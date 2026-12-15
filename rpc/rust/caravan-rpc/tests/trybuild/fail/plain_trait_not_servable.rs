// A trait without #[wagon] is not an interface Caravan serves.
use caravan_rpc::mount::Mount;

pub trait Plain: Send + Sync {
    fn count(&self) -> usize;
}

fn main() {
    let _ = Mount::new().interface::<dyn Plain>();
}
