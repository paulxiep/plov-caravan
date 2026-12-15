use crate::wagon;

#[wagon]
pub trait Local {
    fn ping(&self);
}
