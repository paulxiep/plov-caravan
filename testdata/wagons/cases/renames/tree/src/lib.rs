use caravan_rpc::wagon as seam;

pub mod aliased;

#[seam]
pub trait Renamed {
    fn run(&self);
}
