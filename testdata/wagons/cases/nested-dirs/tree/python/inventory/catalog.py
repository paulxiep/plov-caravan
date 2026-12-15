from caravan_rpc import wagon


@wagon
class Catalog:
    def find(self, sku: str) -> str: ...
