from caravan_rpc import wagon


@wagon(description="sample.interface.json")
class Sample:
    def ping(self) -> None: ...


@wagon(description="folder.interface.json")
class Folder:
    def ping(self) -> None: ...
