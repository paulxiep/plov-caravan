import sys

from caravan_rpc import wagon


@wagon(description="sample.interface.json")
class Sample:
    if sys.version_info >= (3, 12):
        __caravan_pin__ = ("Sample", "1.0.0", "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc")

    def ping(self) -> None: ...
