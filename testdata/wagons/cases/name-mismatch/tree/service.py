from caravan_rpc import wagon


@wagon(description="sample.interface.json")
class Billing:
    def ping(self) -> None: ...


class _Impl:
    def ping(self) -> None: ...


_Impl.__name__ = "Ledger"
wagon(description="sample.interface.json")(_Impl)
