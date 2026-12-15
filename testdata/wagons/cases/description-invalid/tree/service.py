from caravan_rpc import wagon


@wagon(description="broken.interface.json")
class Sample:
    def ping(self) -> None: ...
