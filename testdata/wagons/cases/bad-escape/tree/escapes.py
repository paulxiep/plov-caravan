from caravan_rpc import wagon


@wagon(description="sample\x4.interface.json")
class Sample:
    def ping(self) -> None: ...


@wagon
class Cache:
    def get(self, key: str) -> str: ...
