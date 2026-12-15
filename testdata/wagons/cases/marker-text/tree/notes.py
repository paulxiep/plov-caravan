"""Declares nothing.

    @wagon
    class Example:
        ...
"""

from caravan_rpc import wagon

EXAMPLE = "@wagon(description=None)"
TEMPLATE = '''
@wagon
class Generated:
    ...
'''

# @wagon
# class Commented:
#     ...


def describe() -> str:
    """Use it as ``@wagon`` on a module-level class."""
    return "wagon(Thing)"
