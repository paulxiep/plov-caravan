import contextlib
import sys

from caravan_rpc import wagon

if sys.version_info >= (3, 12):

    @wagon
    class Modern:
        def run(self) -> None: ...

else:

    @wagon
    class Legacy:
        def run(self) -> None: ...

try:

    @wagon(local=True)
    class Cache:
        def get(self, key: str) -> str: ...

except ImportError:
    pass

with contextlib.suppress(ImportError):

    @wagon
    class Optional:
        def run(self) -> None: ...
