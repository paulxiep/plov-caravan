from caravan_rpc import wagon


@wagon(description="sample.interface.json")
class Sample:
    __caravan_pin__: tuple[str, str, str]

    def ping(self) -> None: ...
