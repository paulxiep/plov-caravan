from caravan_rpc import wagon


@wagon
class Fixture:
    def run(self) -> None: ...
