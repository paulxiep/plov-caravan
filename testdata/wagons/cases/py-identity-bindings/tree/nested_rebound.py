from caravan_rpc import wagon

wagon = print


def build():
    @wagon(local=1)
    class Inner:
        def run(self) -> None: ...

    return Inner
