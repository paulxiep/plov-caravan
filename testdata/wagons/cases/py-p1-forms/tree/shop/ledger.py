import caravan_rpc as rpc


@rpc.wagon(local=False)
class Ledger:
    def total(self) -> int: ...
