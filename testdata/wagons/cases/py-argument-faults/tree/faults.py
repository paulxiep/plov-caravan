from caravan_rpc import wagon

PATH = "sample.interface.json"
OPTIONS = {"description": None}


@wagon(description=PATH)
class NotLiteral:
    def run(self) -> None: ...


@wagon(**OPTIONS)
class Unpacked:
    def run(self) -> None: ...


@wagon(description=None, description=None)
class Twice:
    def run(self) -> None: ...


@wagon(version="1.0.0")
class Unknown:
    def run(self) -> None: ...


@wagon("sample.interface.json")
class Positional:
    def run(self) -> None: ...


@wagon(description=None)()
class CalledTwice:
    def run(self) -> None: ...


@wagon(description=f"{PATH}")
class Formatted:
    def run(self) -> None: ...


@wagon(description=1)
class Number:
    def run(self) -> None: ...


@wagon(description=PATH, color="red")
class FirstFault:
    def run(self) -> None: ...


@wagon(*ARGS)
class Starred:
    def run(self) -> None: ...
