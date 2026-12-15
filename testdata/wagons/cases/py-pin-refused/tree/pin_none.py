from caravan_rpc import wagon


@wagon(description="sample.interface.json")
class Sample:
    __caravan_pin__ = None

    def ping(self) -> None: ...
