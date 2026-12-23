package caravan.rpc.generator;

import caravan.rpc.description.DeclaredError;
import caravan.rpc.description.Description;
import caravan.rpc.description.Descriptions;
import caravan.rpc.description.Method;
import caravan.rpc.description.NamedType;
import caravan.rpc.description.Param;
import caravan.rpc.description.ScalarKind;
import caravan.rpc.description.Type;
import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;

/**
 * The descriptions on both sides of each limit of {@link Limits}, built in code and written by the
 * SDK's own writer: each is a valid description (the tests read it back with the reader), and
 * together they are close to a megabyte of JSON, which is why they are not kept as files.
 */
final class LimitFixtures {
  private LimitFixtures() {}

  /** One fixture: its name, its bytes, and the text a refusal names, or {@code null} when it compiles. */
  record Fixture(String name, byte[] bytes, String refusal) {}

  private static final Type STRING = new Type.Scalar(ScalarKind.STRING, false);
  private static final Type INTEGER = new Type.Scalar(ScalarKind.INTEGER, false);

  private static String number(int i) {
    return String.format("%05d", i);
  }

  private static Fixture fixture(String name, Description d, String refusal) {
    byte[] bytes = Descriptions.write(d);
    Descriptions.read(bytes);
    return new Fixture(name, bytes, refusal);
  }

  private static Description withType(String typeName, NamedType type) {
    Method method = new Method("use", List.of(new Param("value", new Type.Ref(typeName, false), Optional.empty())), Optional.empty(), List.of());
    return new Description("Limits", "1.0.0", List.of(method), Map.of(), Map.of(typeName, type));
  }

  private static Description struct(int fields, Type type) {
    List<NamedType.Field> list = new ArrayList<>();
    for (int i = 0; i < fields; i++) {
      list.add(new NamedType.Field("f" + number(i), type, true));
    }
    return withType("Wide", new NamedType.Struct(list));
  }

  private static Description params(int count) {
    List<Param> list = new ArrayList<>();
    for (int i = 0; i < count; i++) {
      list.add(new Param("p" + number(i), STRING, Optional.empty()));
    }
    return new Description("Limits", "1.0.0", List.of(new Method("many", list, Optional.empty(), List.of())), Map.of(), Map.of());
  }

  private static Description enumeration(List<String> values) {
    List<String> sorted = new ArrayList<>(values);
    sorted.sort(caravan.rpc.internal.json.JsonStrings::compare);
    return withType("Kind", new NamedType.Enumeration(sorted));
  }

  private static List<String> numbered(String prefix, int count) {
    List<String> out = new ArrayList<>();
    for (int i = 0; i < count; i++) {
      out.add(prefix + number(i));
    }
    return out;
  }

  private static Description methods(int count) {
    List<Method> list = new ArrayList<>();
    for (int i = 0; i < count; i++) {
      list.add(new Method("m" + number(i), List.of(new Param("x", STRING, Optional.empty())), Optional.of(INTEGER), List.of()));
    }
    return new Description("Limits", "1.0.0", list, Map.of(), Map.of());
  }

  private static Description errors(int count) {
    Map<String, DeclaredError> errors = new TreeMap<>();
    for (String name : numbered("E", count)) {
      errors.put(name, DeclaredError.withoutDetails());
    }
    Method method = new Method("fail", List.of(), Optional.empty(), new ArrayList<>(errors.keySet()));
    return new Description("Limits", "1.0.0", List.of(method), errors, Map.of());
  }

  private static JsonValue integers(int count) {
    List<JsonValue> items = new ArrayList<>();
    for (int i = 0; i < count; i++) {
      items.add(JsonValue.NumberValue.of(i));
    }
    return new JsonValue.ArrayValue(items);
  }

  private static Param listDefault(String name, int items) {
    return new Param(name, new Type.ListOf(INTEGER, false), Optional.of(integers(items)));
  }

  private static Description defaults(Param... params) {
    return new Description("Limits", "1.0.0", List.of(new Method("defaults", List.of(params), Optional.empty(), List.of())), Map.of(), Map.of());
  }

  /**
   * Texts past one class-file constant: defaults of 66,000 ASCII characters, of 21,846 three-byte
   * characters (65,538 bytes), of 16,000 characters outside the BMP (96,000 bytes of modified
   * UTF-8), a bytes default of 66,668 base64 characters, and a long enum value; the description
   * itself is then far past one constant, and the file embeds it.
   */
  private static Description longStrings() {
    String value = "a".repeat(59_000);
    Map<String, NamedType> types = new LinkedHashMap<>();
    types.put("Kind", new NamedType.Enumeration(sortedCopy(List.of(value, "short"))));
    List<Param> params = List.of(
        new Param("ascii", STRING, Optional.of(new JsonValue.StringValue("b".repeat(66_000)))),
        new Param("blob", new Type.Scalar(ScalarKind.BYTES, false),
            Optional.of(new JsonValue.StringValue(java.util.Base64.getEncoder().encodeToString(new byte[50_001])))),
        new Param("emoji", STRING, Optional.of(new JsonValue.StringValue("\ud83d\ude00".repeat(16_000)))),
        new Param("euro", STRING, Optional.of(new JsonValue.StringValue("\u20ac".repeat(21_846)))),
        new Param("kind", new Type.Ref("Kind", false), Optional.of(new JsonValue.StringValue(value))));
    Method method = new Method("long", params, Optional.empty(), List.of());
    return new Description("Limits", "1.0.0", List.of(method), Map.of(), types);
  }

  private static List<String> sortedCopy(List<String> values) {
    List<String> sorted = new ArrayList<>(values);
    sorted.sort(caravan.rpc.internal.json.JsonStrings::compare);
    return sorted;
  }

  private static Description fieldNames(int total) {
    // Two fields whose Java names, each with its separator, hold total bytes.
    int first = total / 2 - 1;
    int second = total - first - 2;
    List<NamedType.Field> fields = List.of(
        new NamedType.Field("a".repeat(first), STRING, true), new NamedType.Field("b".repeat(second), STRING, true));
    return withType("Named", new NamedType.Struct(fields));
  }

  private static Description methodNamed(int pascalLength) {
    Method method = new Method("a".repeat(pascalLength), List.of(), Optional.empty(), List.of());
    return new Description("Billing", "1.0.0", List.of(method), Map.of(), Map.of());
  }

  private static Description interfaceNamed(int length) {
    return new Description("A" + "a".repeat(length - 1), "1.0.0", List.of(), Map.of(), Map.of());
  }

  /** Every fixture, the one that compiles before the one that is refused. */
  static List<Fixture> all() {
    List<Fixture> out = new ArrayList<>();
    out.add(fixture("struct-254-strings", struct(254, STRING), null));
    out.add(fixture("struct-255-strings", struct(255, STRING), "the named type Wide take 255 parameter slots"));
    out.add(fixture("struct-127-longs", struct(127, INTEGER), null));
    out.add(fixture("struct-128-longs", struct(128, INTEGER), "the named type Wide take 256 parameter slots"));
    out.add(fixture("params-254", params(254), null));
    out.add(fixture("params-255", params(255), "the arguments of method many take 255 parameter slots"));
    out.add(fixture("enum-2000", enumeration(numbered("v", 2_000)), null));
    out.add(fixture("enum-2001", enumeration(numbered("v", 2_001)), "the named type Kind is an enum of 2001 values"));
    out.add(fixture("enum-constant-60000", enumeration(List.of("\u00e9".repeat(7_500))), null));
    out.add(fixture("enum-constant-60008", enumeration(List.of("\u00e9".repeat(7_501))), "has a value whose constant name is longer than 60000"));
    out.add(fixture("methods-1000", methods(1_000), null));
    out.add(fixture("methods-1001", methods(1_001), "Limits has 1001 methods"));
    out.add(fixture("types-2000", errors(2_000), null));
    out.add(fixture("types-2001", errors(2_001), "Limits has 2001 declared errors and named types"));
    out.add(fixture("default-1000", defaults(listDefault("values", 999)), null));
    out.add(fixture("default-1001", defaults(listDefault("values", 1_000)), "the default of parameter values of method defaults holds 1001 values"));
    Param[] five = {listDefault("a", 999), listDefault("b", 999), listDefault("c", 999), listDefault("d", 999), listDefault("e", 999)};
    out.add(fixture("method-defaults-5000", defaults(five), null));
    Param[] more = java.util.Arrays.copyOf(five, 6);
    more[5] = new Param("f", INTEGER, Optional.of(JsonValue.NumberValue.of(1)));
    out.add(fixture("method-defaults-5001", defaults(more), "the defaults of method defaults hold 5001 values"));
    out.add(fixture("long-strings", longStrings(), null));
    out.add(fixture("field-names-60000", fieldNames(60_000), null));
    out.add(fixture("field-names-60001", fieldNames(60_001), "the named type Named have names of 60001 bytes together"));
    out.add(fixture("class-file-name-255", methodNamed(236), null));
    out.add(fixture("class-file-name-256", methodNamed(237), "class file name Billing$Aaaaaaaaaaaaaaaa"));
    out.add(fixture("interface-name-128", interfaceNamed(128), null));
    out.add(fixture("interface-name-129", interfaceNamed(129), "the interface name is longer than 128 characters"));
    return out;
  }
}
