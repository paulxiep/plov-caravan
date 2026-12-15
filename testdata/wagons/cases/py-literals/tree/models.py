from caravan_rpc import wagon


@wagon(description=("sample" ".interface.json"))
class Sample:
    def ping(self) -> None: ...


@wagon(description=None)
class Plain:
    def run(self) -> None: ...
