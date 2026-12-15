from caravan_rpc import wagon


@wagon(description="vendor/sample.interface.json")
class Sample:
    def ping(self) -> None: ...
