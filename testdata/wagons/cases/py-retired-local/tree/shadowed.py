from caravan_rpc import wagon

wagon = print


@wagon(local=True)
class Shadowed:
    def run(self) -> None: ...
