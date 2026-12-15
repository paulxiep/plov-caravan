from caravan_rpc import wagon


@wagon
class Before:
    def run(self) -> None: ...


wagon = None
