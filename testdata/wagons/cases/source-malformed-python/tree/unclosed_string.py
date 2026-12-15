from caravan_rpc import wagon


@wagon
class Before:
    def run(self) -> None: ...


NOTE = """never closed

@wagon
class After:
    def run(self) -> None: ...
