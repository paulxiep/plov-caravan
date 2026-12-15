import caravan_rpc

def patch():
    caravan_rpc.wagon = caravan_rpc.wagon(local=True)

patch()

@caravan_rpc.wagon
class Cache: pass
