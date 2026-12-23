package caravan.rpc.internal.settings;

import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.Utf8;
import java.math.BigInteger;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * {@code CARAVAN_RPC_PEERS}: one JSON object from interface name to how it is reached ({@code
 * wire/startup-v2.md} §8). The whole table is validated, whichever of its entries a process uses.
 */
public final class PeerTable {
  private PeerTable() {}

  /** How a table entry reaches its interface. */
  public enum Mode {
    INPROC,
    HTTP,
    FUNCTION
  }

  /**
   * One entry: {@code url} ({@code url}, or {@code function_url} for a function entry), the
   * settings that hold the address and the token, and the deadline; null where not given.
   */
  public record Entry(Mode mode, String url, String urlSetting, String tokenSetting, Long timeoutMs) {}

  private static final Pattern INTERFACE_NAME = Pattern.compile("[A-Z][A-Za-z0-9]*");
  private static final Pattern SETTING_NAME = Pattern.compile("[A-Za-z_][A-Za-z0-9_]*");
  private static final Pattern POSITIVE_INTEGER = Pattern.compile("[1-9][0-9]*");
  private static final BigInteger LONG_MAX = BigInteger.valueOf(Long.MAX_VALUE);

  // Entries sit one level inside the table, and nothing inside an entry is an object or an array.
  private static final int MAX_DEPTH = 2;

  private static final Set<String> INPROC_KEYS = Set.of("mode");
  private static final Set<String> HTTP_KEYS = Set.of("mode", "url", "urlSetting", "tokenSetting", "timeout_ms");
  private static final Set<String> FUNCTION_KEYS = Set.of("mode", "url", "function_url", "timeout_ms");

  /** The table by interface name, in its order, or null when the table or any entry is invalid. */
  public static Map<String, Entry> parse(String source) {
    JsonReader.Result parsed = JsonReader.parse(Utf8.encode(source), MAX_DEPTH);
    if (!(parsed instanceof JsonReader.Parsed)) {
      return null;
    }
    Map<String, JsonNode> table = members(((JsonReader.Parsed) parsed).value());
    if (table == null) {
      return null;
    }
    Map<String, Entry> out = new LinkedHashMap<>();
    for (Map.Entry<String, JsonNode> member : table.entrySet()) {
      Entry entry = entry(member.getValue());
      if (!INTERFACE_NAME.matcher(member.getKey()).matches() || entry == null) {
        return null;
      }
      out.put(member.getKey(), entry);
    }
    return Collections.unmodifiableMap(out);
  }

  /** The members of {@code node} by name, or null when it is no object or repeats a name. */
  private static Map<String, JsonNode> members(JsonNode node) {
    if (!(node instanceof JsonNode.ObjectNode)) {
      return null;
    }
    Map<String, JsonNode> byName = new LinkedHashMap<>();
    for (JsonNode.Member member : ((JsonNode.ObjectNode) node).members()) {
      if (byName.put(member.key().value(), member.value()) != null) {
        return null;
      }
    }
    return byName;
  }

  private static String text(JsonNode node) {
    return node instanceof JsonNode.StringNode ? ((JsonNode.StringNode) node).value() : null;
  }

  private static String settingName(JsonNode node) {
    String value = text(node);
    return value != null && SETTING_NAME.matcher(value).matches() ? value : null;
  }

  private static String baseAddress(JsonNode node) {
    String value = text(node);
    return value != null && Addresses.parseBaseAddress(value) != null ? value : null;
  }

  // A positive integer is the digits alone: 1.0 and 1e3 are not integers here. One too large for a
  // long waits as long as a long can count.
  private static Long timeout(JsonNode node) {
    if (!(node instanceof JsonNode.NumberNode)) {
      return null;
    }
    String raw = ((JsonNode.NumberNode) node).raw();
    if (!POSITIVE_INTEGER.matcher(raw).matches()) {
      return null;
    }
    BigInteger value = new BigInteger(raw);
    return value.compareTo(LONG_MAX) > 0 ? Long.MAX_VALUE : value.longValue();
  }

  private static Mode mode(String text) {
    if (text == null) {
      return null;
    }
    switch (text) {
      case "inproc":
        return Mode.INPROC;
      case "http":
        return Mode.HTTP;
      case "function":
      case "lambda":
        return Mode.FUNCTION;
      default:
        return null;
    }
  }

  private static Set<String> keys(Mode mode) {
    switch (mode) {
      case INPROC:
        return INPROC_KEYS;
      case HTTP:
        return HTTP_KEYS;
      default:
        return FUNCTION_KEYS;
    }
  }

  private static Entry entry(JsonNode node) {
    Map<String, JsonNode> fields = members(node);
    if (fields == null) {
      return null;
    }
    Mode mode = mode(text(fields.get("mode")));
    if (mode == null || !keys(mode).containsAll(fields.keySet())) {
      return null;
    }
    Long timeoutMs = timeout(fields.get("timeout_ms"));
    if (fields.containsKey("timeout_ms") && timeoutMs == null) {
      return null;
    }
    if (mode == Mode.INPROC) {
      return new Entry(mode, null, null, null, null);
    }
    if (mode == Mode.FUNCTION) {
      if (fields.containsKey("url") == fields.containsKey("function_url")) {
        return null;
      }
      String url = baseAddress(fields.containsKey("url") ? fields.get("url") : fields.get("function_url"));
      return url == null ? null : new Entry(mode, url, null, null, timeoutMs);
    }
    if (fields.containsKey("url") == fields.containsKey("urlSetting")) {
      return null;
    }
    String url = baseAddress(fields.get("url"));
    String urlSetting = settingName(fields.get("urlSetting"));
    String tokenSetting = settingName(fields.get("tokenSetting"));
    if (fields.containsKey("url") && url == null
        || fields.containsKey("urlSetting") && urlSetting == null
        || fields.containsKey("tokenSetting") && tokenSetting == null) {
      return null;
    }
    return new Entry(mode, url, urlSetting, tokenSetting, timeoutMs);
  }
}
