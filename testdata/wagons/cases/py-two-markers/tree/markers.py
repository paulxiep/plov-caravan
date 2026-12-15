import caravan_rpc
from caravan_rpc import wagon


@wagon
@caravan_rpc.wagon()
class Same:
    def run(self) -> None: ...


@wagon(description="sample.interface.json")
@caravan_rpc.wagon
class Different:
    def run(self) -> None: ...
