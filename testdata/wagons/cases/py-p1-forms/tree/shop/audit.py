from caravan_rpc import (
    client,
    wagon as wagon,
)


@wagon
class Audit:
    def record(self, event: str) -> None: ...


def auditor() -> Audit:
    return client(Audit)
