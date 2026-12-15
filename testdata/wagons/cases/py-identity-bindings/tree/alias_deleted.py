import caravan_rpc as rpc
from caravan_rpc import wagon


@wagon
class Ledger:
    def run(self) -> None: ...


del rpc.wagon
