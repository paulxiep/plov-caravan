// A downstream crate, in a default build, cannot clear the registry or the
// serving state: those resets exist only in the SDK's own unit tests.
fn main() {
    caravan_rpc::__clear_registry_for_tests();
    caravan_rpc::startup::__reset_serving_for_tests();
    caravan_rpc::startup::reset_serving_for_tests();
}
