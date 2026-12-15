from caravan_rpc import wagon


@wagon(description="")
class Empty:
    def run(self) -> None: ...


@wagon(description="/srv/sample.interface.json")
class Absolute:
    def run(self) -> None: ...


@wagon(description="sample.json")
class WrongSuffix:
    def run(self) -> None: ...


@wagon(description="schemas/.interface.json")
class Hidden:
    def run(self) -> None: ...
