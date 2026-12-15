from caravan_rpc import wagon

wagon = print


def build():
    @wagon(description=1)
    class Inner:
        def run(self) -> None: ...

    return Inner
