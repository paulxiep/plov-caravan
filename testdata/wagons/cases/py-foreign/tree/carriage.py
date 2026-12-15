from trains import wagon


@wagon
class Carriage:
    def seat(self, row: int) -> None: ...
