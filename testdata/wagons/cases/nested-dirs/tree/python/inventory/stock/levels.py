from caravan_rpc import wagon


@wagon
class Levels:
    def count(self, sku: str) -> int: ...
