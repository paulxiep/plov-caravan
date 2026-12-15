from caravan_rpc import wagon


@wagon(description="../shared/sample.interface.json")
class Sample:
    def ping(self) -> None: ...
