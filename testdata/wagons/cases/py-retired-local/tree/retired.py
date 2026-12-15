from caravan_rpc import wagon

SPLIT = False
PATH = "sample.interface.json"


@wagon(local=True)
class TrueFlag:
    def run(self) -> None: ...


@wagon(local=False)
class FalseFlag:
    def run(self) -> None: ...


@wagon(local=SPLIT)
class NotLiteral:
    def run(self) -> None: ...


@wagon
@wagon(local=True)
class Stacked:
    def run(self) -> None: ...


@wagon(local=True, color="red")
class RetiredFirst:
    def run(self) -> None: ...


@wagon(color="red", local=True)
class UnknownFirst:
    def run(self) -> None: ...


@wagon(description=PATH, local=True)
class BesideNotLiteral:
    def run(self) -> None: ...


class Called:
    def run(self) -> None: ...


wagon(local=True)(Called)


def build():
    @wagon(local=True)
    class Inner:
        def run(self) -> None: ...

    return Inner
