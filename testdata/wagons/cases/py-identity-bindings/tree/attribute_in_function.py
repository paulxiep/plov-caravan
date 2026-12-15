import caravan_rpc

def patch():
    caravan_rpc.wagon = caravan_rpc.wagon(description="sample.interface.json")

patch()

@caravan_rpc.wagon
class Cache: pass
