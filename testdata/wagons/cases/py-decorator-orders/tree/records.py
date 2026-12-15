from dataclasses import dataclass

import trains
from caravan_rpc import wagon


@dataclass
@wagon
class Above:
    name: str


@wagon
@dataclass
class Below:
    name: str


@trains.wagon
@wagon()
class ForeignAbove:
    name: str


@wagon
@trains.wagon
class ForeignBelow:
    name: str
