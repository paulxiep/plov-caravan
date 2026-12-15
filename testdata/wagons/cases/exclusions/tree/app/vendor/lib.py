from caravan_rpc import wagon


@wagon
class Vendored:
    def run(self) -> None: ...
