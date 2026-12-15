from caravan_rpc import wagon


def pick(options: dict[str, object]) -> object:
    if (wagon := options.get("wagon")) is not None:
        return wagon
    return None


@wagon
class Walrus:
    def run(self) -> None: ...
