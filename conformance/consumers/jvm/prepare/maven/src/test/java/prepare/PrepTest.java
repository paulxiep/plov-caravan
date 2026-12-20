package prepare;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class PrepTest {
    @Test
    void greets() {
        assertEquals("prepared", Prep.greeting());
    }
}
