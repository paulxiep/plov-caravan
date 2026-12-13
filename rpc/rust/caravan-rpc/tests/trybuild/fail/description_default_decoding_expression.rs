// An expression that decodes JSON text is an expression like any other: a
// described wagon reads `#[default = …]` as one of the forms, and this is
// none of them. The JSON form is the attribute `#[default(json = "…")]`.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/default-bytes.interface.json")]
pub trait Tagger: Send + Sync {
    fn tag(
        &self,
        #[default = core::result::Result::expect(caravan_rpc::codec::from_wire_str("[72,105]"), "constant byte list")]
        data: Vec<u8>,
    ) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
