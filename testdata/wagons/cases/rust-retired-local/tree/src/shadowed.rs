use crate::wagon;

#[wagon(identity)]
pub trait Shadowed {
    fn ping(&self);
}
