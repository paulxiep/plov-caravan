import caravan_rpc


@caravan_rpc.wagon
class Billing:
    def charge(self, cents: int) -> None: ...
