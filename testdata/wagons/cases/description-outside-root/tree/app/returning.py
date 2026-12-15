from caravan_rpc import wagon


@wagon(description="../app/sample.interface.json")
class Sample:
    def ping(self) -> None: ...
