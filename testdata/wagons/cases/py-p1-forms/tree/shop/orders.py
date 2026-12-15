from caravan_rpc import wagon


@wagon
class Orders:
    def place(self, item: str) -> str: ...


@wagon()
class Stock:
    def count(self) -> int: ...
