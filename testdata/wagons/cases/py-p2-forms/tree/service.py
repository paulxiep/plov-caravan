from caravan_rpc import wagon


class Alpha:
    def run(self) -> None: ...


wagon(Alpha)


class Beta:
    def run(self) -> None: ...


wagon(description=None)(Beta)


class _GammaImpl:
    def run(self) -> None: ...


_GammaImpl.__name__ = "Gamma"
Gamma = wagon(_GammaImpl)


class Sample:
    def ping(self) -> None: ...


SampleWagon = wagon(description="sample.interface.json")(Sample)
