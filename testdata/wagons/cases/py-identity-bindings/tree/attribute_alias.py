import caravan_rpc as rpc
import caravan_rpc

rpc.wagon = rpc.wagon(local=True)


@caravan_rpc.wagon
class Cache:
    def get(self) -> None: ...
