from caravan_rpc import wagon


@wagon(
    description=(
        u"sample"
        r".interface.json"
    ),
)
class Sample:
    def ping(self) -> None: ...
