import caravan_rpc.testing


@caravan_rpc.wagon
class Reports:
    def daily(self) -> str: ...
