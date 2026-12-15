from caravan_rpc import wagon

NAME = "Sample"
VERSION = "1.0.0"
DIGEST = "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc"


@wagon(description="sample.interface.json")
class Sample:
    NAME = None
    __caravan_pin__ = (NAME, VERSION, DIGEST)

    def ping(self) -> None: ...
