from caravan_rpc import wagon

SPLIT = False
OPTIONS = {"local": True}


@wagon(local=SPLIT)
class NotLiteral:
    def run(self) -> None: ...


@wagon(**OPTIONS)
class Unpacked:
    def run(self) -> None: ...


@wagon(local=True, local=False)
class Twice:
    def run(self) -> None: ...


@wagon(version="1.0.0")
class Unknown:
    def run(self) -> None: ...


@wagon("sample.interface.json")
class Positional:
    def run(self) -> None: ...


@wagon(local=True)()
class CalledTwice:
    def run(self) -> None: ...


@wagon(description=f"{SPLIT}.interface.json")
class Formatted:
    def run(self) -> None: ...


@wagon(local=1)
class Number:
    def run(self) -> None: ...


@wagon(local=SPLIT, color="red")
class FirstFault:
    def run(self) -> None: ...


@wagon(*ARGS)
class Starred:
    def run(self) -> None: ...
