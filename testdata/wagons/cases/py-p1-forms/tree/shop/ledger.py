import caravan_rpc as rpc


@rpc.wagon(description=None)
class Ledger:
    def total(self) -> int: ...
