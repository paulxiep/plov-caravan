// An interface that must stay in its process is an ordinary trait, without
// #[wagon]: an associated constant and a borrowed result are ordinary Rust.
use std::sync::Arc;

pub trait LocalCache: Send + Sync {
    const CAPACITY: usize;
    fn lookup(&self, key: &str) -> &str;
}

struct Fixed(String);

impl LocalCache for Fixed {
    const CAPACITY: usize = 1;
    fn lookup(&self, _key: &str) -> &str {
        &self.0
    }
}

fn first<C: LocalCache>(cache: &C) -> &str {
    cache.lookup("any")
}

fn main() {
    let cache = Arc::new(Fixed("kept".to_string()));
    assert_eq!(first(&*cache), "kept");
    assert_eq!(Fixed::CAPACITY, 1);
}
