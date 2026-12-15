from caravan_rpc import wagon


@wagon
class Tool:
    def run(self) -> None: ...
