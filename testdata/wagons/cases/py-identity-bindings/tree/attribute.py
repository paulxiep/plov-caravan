import caravan_rpc

caravan_rpc.wagon = caravan_rpc.wagon


@caravan_rpc.wagon
class Patched:
    def run(self) -> None: ...
