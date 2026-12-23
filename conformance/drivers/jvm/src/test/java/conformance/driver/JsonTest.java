package conformance.driver;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import org.junit.jupiter.api.Test;

class JsonTest {
  @Test
  void numbersKeepTheirText() {
    String text = "{\"a\":1.0,\"b\":-0,\"c\":9007199254740993,\"d\":1E5,\"e\":[true,null,\"x\"]}";
    assertEquals(text, Json.write(Json.parse(text)));
  }

  @Test
  void stringsEscapeAndUnescape() {
    assertEquals("a\"b\\c\n\u0001\u00e9\ud83d\ude00", ((caravan.rpc.json.JsonValue.StringValue) Json.parse("\"a\\\"b\\\\c\\n\\u0001\u00e9\\ud83d\\ude00\"")).value());
    assertEquals("\"a\\\"b\\\\c\\n\\u0001\u00e9\"", Json.write(new caravan.rpc.json.JsonValue.StringValue("a\"b\\c\n\u0001\u00e9")));
  }

  @Test
  void aRepeatedNameAndTrailingTextAreRefused() {
    assertThrows(IllegalArgumentException.class, () -> Json.parse("{\"a\":1,\"a\":2}"));
    assertThrows(IllegalArgumentException.class, () -> Json.parse("1 2"));
  }
}
