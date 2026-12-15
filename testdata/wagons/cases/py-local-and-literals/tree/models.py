from caravan_rpc import wagon


@wagon(local=True)
class TokenCache:
    def get(self, key: str) -> str: ...


@wagon(local=(True))
class Sessions:
    def open(self, user: str) -> str: ...


@wagon(local=False, description=("sample" ".interface.json"))
class Sample:
    def ping(self) -> None: ...


@wagon(description=None)
class Plain:
    def run(self) -> None: ...
