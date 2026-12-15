from caravan_rpc import wagon


@wagon
class Billing:
    def charge(self, cents: int) -> None: ...
