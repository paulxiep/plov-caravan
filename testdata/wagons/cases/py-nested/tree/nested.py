from caravan_rpc import wagon


def build():
    @wagon
    class Inner:
        def run(self) -> None: ...

    return Inner


class Outer:
    @wagon
    class Member:
        def run(self) -> None: ...


@wagon
def handler() -> None: ...


class Later:
    def run(self) -> None: ...


def register() -> None:
    wagon(Later)


def shadowing():
    wagon = print

    @wagon
    class Shadowed:
        def run(self) -> None: ...

    return Shadowed


def factory():
    @wagon(version="1.0.0")
    class Faulty:
        def run(self) -> None: ...

    return Faulty


class Scope:
    wagon = wagon(description=None)

    @wagon
    class Cache:
        def get(self, key: str) -> str: ...


def decorate(wagon):
    @wagon
    class Wrapped:
        def run(self) -> None: ...

    return Wrapped


seam = wagon


@wagon
class Listed:
    def run(self) -> None: ...
