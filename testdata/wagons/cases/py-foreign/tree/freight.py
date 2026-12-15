import trains


@trains.wagon
class Freight:
    def load(self, tons: int) -> None: ...
