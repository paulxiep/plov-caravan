from caravan_rpc import wagon

for wagon in ():
    pass


@wagon
class Looped:
    def run(self) -> None: ...
