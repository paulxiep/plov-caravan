package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import caravan.rpc.description.DescriptionException;
import caravan.rpc.description.Descriptions;
import caravan.rpc.description.ReadDescription;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Random;
import java.util.Set;
import java.util.StringJoiner;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Random valid descriptions, generated in both bindings in varied packages, compiled at {@code --release 17} with
 * every lint warning an error, and loaded with each handle read: any file that does not compile or load, and any refusal other than the
 * documented one for Java names that differ only by case, fails the test. The descriptions mix
 * every type of the format, nesting, self-reference, defaults (null, one null element, empty,
 * nested), long names, names that are Java or Scala keywords or the file's own names, and texts
 * with Unicode, control characters and escapes.
 *
 * <p>A run is bounded: {@value #COUNT} descriptions from a fixed seed. The system properties
 * {@code caravan.random.count} and {@code caravan.random.seed} run a larger campaign. A failing
 * description is kept under {@code target/random-failures}.
 */
class RandomDescriptionsTest {
  @TempDir
  Path work;

  static final int COUNT = 200;
  private static final int BATCH = 24;

  /** Packages a description's two bindings go in: varied, {@code $} and {@code java} as a later segment included. */
  private static final List<String> PACKAGES = List.of("prov", "org.java.orders", "javax.orders", "javafx.x", "a.b$c", "$", "_x.y_", "o1.o2.o3",
      "x$", "orders");

  /** The source path of {@code self} in {@code pkg}. */
  private static String file(String pkg, String self) {
    return pkg.replace('.', '/') + "/" + self + ".java";
  }

  /** Whether two of the nested names the generator gives {@code read} differ only by case: the collision the refusal names. */
  private static boolean caseCollision(ReadDescription read) {
    Set<String> folded = new HashSet<>();
    for (String nested : NestedNames.RESERVED.assign(read.description()).all().values()) {
      if (!folded.add(nested.toLowerCase(Locale.ROOT))) {
        return true;
      }
    }
    return false;
  }

  @Test
  void randomDescriptionsCompileAndLoadInBothBindings() throws IOException {
    int count = Integer.getInteger("caravan.random.count", COUNT);
    long seed = Long.getLong("caravan.random.seed", 20261220L);
    int compiled = 0;
    int loaded = 0;
    int caseOnly = 0;
    List<String> failures = new ArrayList<>();
    for (int start = 0; start < count; start += BATCH) {
      Map<String, String> sources = new LinkedHashMap<>();
      Map<String, byte[]> descriptions = new LinkedHashMap<>();
      Map<String, String[]> files = new LinkedHashMap<>();
      for (int i = start; i < Math.min(count, start + BATCH); i++) {
        Random random = new Random(seed * 1_000_003L + i);
        byte[] bytes = new Shape(random, "Shape" + i).bytes();
        ReadDescription read = Files2.read(bytes);
        String self = read.description().name();
        String provider = PACKAGES.get(random.nextInt(PACKAGES.size()));
        String caller = provider + ".call";
        try {
          String providerText = JavaFile.write(read, bytes, new JavaFile.Options(provider, false, "s.interface.json"));
          String callerText = JavaFile.write(read, bytes, new JavaFile.Options(caller, true, "s.interface.json"));
          sources.put(file(provider, self), providerText);
          sources.put(file(caller, self), callerText);
          descriptions.put(self, bytes);
          files.put(self, new String[] {file(provider, self), file(caller, self)});
        } catch (Refusal e) {
          if (e.reason() == Refusal.Reason.NAMES_DIFFER_ONLY_BY_CASE && caseCollision(read)) {
            caseOnly++;
          } else {
            keep(seed, i, bytes);
            failures.add(self + " (seed " + seed + ", index " + i + ") refused (" + e.reason() + "): " + e.getMessage());
          }
        }
      }
      if (sources.isEmpty()) {
        continue;
      }
      Javac.Result result = Javac.compile(Files.createTempDirectory(work, "batch"), sources);
      if (result.success() && result.diagnostics().isEmpty()) {
        compiled += descriptions.size();
        loaded += result.handles().size();
        continue;
      }
      // Find which ones fail, one at a time.
      for (Map.Entry<String, byte[]> entry : descriptions.entrySet()) {
        String self = entry.getKey();
        String[] pair = files.get(self);
        Javac.Result one = Javac.compile(Files.createTempDirectory(work, "one"), Map.of(pair[0], sources.get(pair[0]), pair[1], sources.get(pair[1])));
        if (one.success() && one.diagnostics().isEmpty()) {
          compiled++;
          loaded += one.handles().size();
        } else {
          keep(seed, Integer.parseInt(self.substring("Shape".length())), entry.getValue());
          String d = one.diagnostics();
          failures.add(self + " (seed " + seed + ") does not compile or load:\n" + d.substring(0, Math.min(3000, d.length())));
        }
      }
    }
    System.out.println("random descriptions: seed " + seed + ", " + count + " generated, " + compiled + " compiled in both bindings, " + loaded
        + " handles loaded, " + caseOnly + " refused for names that differ only by case, " + failures.size() + " failed");
    if (!failures.isEmpty()) {
      fail(failures.size() + " of " + count + " failed:\n" + String.join("\n", failures.subList(0, Math.min(5, failures.size()))));
    }
    assertEquals(count, compiled + caseOnly);
    assertEquals(2 * compiled, loaded, "every file loaded and its handle read");
    assertTrue(compiled >= count * 9 / 10, "too many refused: " + caseOnly);
  }

  private static void keep(long seed, int index, byte[] bytes) throws IOException {
    Path dir = Files.createDirectories(Path.of("target/random-failures"));
    Files.write(dir.resolve(seed + "-" + index + ".interface.json"), bytes);
  }

  /** One random description, built as JSON text and put in its one byte form by the formatter. */
  static final class Shape {
    private final Random random;
    private final String self;
    private final Map<String, String> defs = new LinkedHashMap<>();
    private final Map<String, Def> shapes = new LinkedHashMap<>();
    private final Map<String, String> errors = new LinkedHashMap<>();
    private final Set<String> upperNames = new HashSet<>();

    /** A named type as the generator of values needs it: a struct's fields, or an enum's values. */
    private record Def(Map<String, Ty> fields, Set<String> required, List<String> values) {}

    /** A type of the format, as text and as what a value of it may be. */
    private record Ty(String json, String kind, boolean nullable, Ty inner, String ref) {}

    Shape(Random random, String self) {
      this.random = random;
      this.self = self;
      upperNames.add(self.toLowerCase(Locale.ROOT));
    }

    private boolean chance(int percent) {
      return random.nextInt(100) < percent;
    }

    private <T> T pick(List<T> items) {
      return items.get(random.nextInt(items.size()));
    }

    // ----- names -----

    private static final List<String> LOWER = List.of("class", "of", "java", "caravan", "sealed", "permits", "record", "default", "wagon", "args",
        "input", "to_string", "hash_code", "equals", "get_class", "values", "value_of", "wire", "from_wire", "details", "message", "code", "ctx",
        "provider", "blocking", "enum", "var", "yield", "this", "super", "new", "null", "true", "o", "t", "a", "c", "invoker", "calls", "local",
        "description", "caller", "type", "object", "given", "match", "implicit", "lazy", "def", "val", "item", "id", "2", "x9");
    private static final List<String> UPPER = List.of("Charge", "Args", "Input", "Provider", "Blocking", "Pay", "Kind", "Node", "Row", "Wagon",
        "Enum", "Desc", "String", "List", "Map", "Object", "Record", "Override", "Void", "Long", "Opt", "Caller", "Plumbing", "WAGON", "X", "Error");

    /** A method, parameter or field name: snake case from words, some of them long. */
    private String lower() {
      StringBuilder name = new StringBuilder();
      int words = 1 + random.nextInt(3);
      for (int i = 0; i < words; i++) {
        String word = pick(LOWER);
        if (i == 0 && Character.isDigit(word.charAt(0))) {
          word = "n" + word;
        }
        name.append(i == 0 ? "" : random.nextBoolean() ? "_" : "__").append(word);
      }
      if (chance(4)) {
        name.append("_").append("l".repeat(40 + random.nextInt(20)));
      }
      if (chance(10)) {
        name.append("_");
      }
      return name.toString();
    }

    /** The camelCase form of a name, by which two names of one scope collide ({@code wire/interface.md} §7). */
    static String camel(String name) {
      StringBuilder out = new StringBuilder();
      boolean first = true;
      for (String part : name.split("_")) {
        if (part.isEmpty()) {
          continue;
        }
        out.append(first ? part : Character.toUpperCase(part.charAt(0)) + part.substring(1));
        first = false;
      }
      return out.toString();
    }

    /** {@code count} lower names whose camelCase forms differ. */
    private List<String> lowerNames(int count) {
      List<String> out = new ArrayList<>();
      Set<String> camels = new HashSet<>();
      for (int tries = 0; out.size() < count && tries < count * 20; tries++) {
        String name = lower();
        if (camels.add(camel(name))) {
          out.add(name);
        }
      }
      return out;
    }

    /** A named type or error name, new in the interface's one scope of such names. */
    private String upper() {
      while (true) {
        StringBuilder name = new StringBuilder(pick(UPPER));
        if (chance(60)) {
          name.append(pick(UPPER));
        }
        if (chance(20)) {
          name.append(random.nextInt(10));
        }
        if (upperNames.add(name.toString().toLowerCase(Locale.ROOT))) {
          return name.toString();
        }
      }
    }

    // ----- texts -----

    private static final List<String> PIECES = List.of("a", "Z", " ", "\"", "\\", "*/", "/*", "\\u0041", "\u0000", "\u0001", "\n", "\r", "\t",
        "\u001f", "\u007f", "\u0080", "\u00e9", "\u20ac", "\u4e2d", "\u2028", "\u2029", "\ufeff", "\ud83d\ude00", "\ud800\udc00", "class", "%n", "$",
        "'", "{@code", "}", "-", "0", "9", "_", ".");

    private String text() {
      return text(true);
    }

    private String text(boolean mayBeLong) {
      if (mayBeLong && chance(2)) {
        return "\u00e9".repeat(35_000) + "x";
      }
      StringBuilder out = new StringBuilder();
      int pieces = random.nextInt(6);
      for (int i = 0; i < pieces; i++) {
        out.append(pick(PIECES));
      }
      return out.toString();
    }

    static String json(String text) {
      StringBuilder out = new StringBuilder("\"");
      for (int i = 0; i < text.length(); i++) {
        char c = text.charAt(i);
        if (c == '"' || c == '\\') {
          out.append('\\').append(c);
        } else if (c < 0x20) {
          out.append(String.format("\\u%04x", (int) c));
        } else {
          out.append(c);
        }
      }
      return out.append('"').toString();
    }

    // ----- types -----

    private Ty scalar(String kind, boolean nullable) {
      String type = nullable ? "[\"" + (kind.equals("bytes") ? "string" : kind) + "\",\"null\"]" : "\"" + (kind.equals("bytes") ? "string" : kind) + "\"";
      String json = kind.equals("bytes") ? "{\"contentEncoding\":\"base64\",\"type\":" + type + "}" : "{\"type\":" + type + "}";
      return new Ty(json, kind, nullable, null, null);
    }

    /** A random type, at most {@code depth} levels deep; {@code nullable} forces a nullable one. */
    private Ty type(int depth, boolean nullable, String within) {
      return type(depth, nullable, false, within);
    }

    /** A random type; {@code nullable} forces a nullable one, {@code never} a type that is not nullable. */
    private Ty type(int depth, boolean nullable, boolean never, String within) {
      boolean n = !never && (nullable || chance(25));
      int choice = depth <= 0 ? random.nextInt(5) : random.nextInt(9);
      switch (choice) {
        case 0:
          return scalar("boolean", n);
        case 1:
          return scalar("integer", n);
        case 2:
          return scalar("number", n);
        case 3:
          return scalar("string", n);
        case 4:
          return scalar("bytes", n);
        case 5: {
          Ty items = type(depth - 1, false, within);
          return new Ty("{\"items\":" + items.json() + ",\"type\":" + (n ? "[\"array\",\"null\"]" : "\"array\"") + "}", "list", n, items, null);
        }
        case 6: {
          Ty values = type(depth - 1, false, within);
          return new Ty("{\"additionalProperties\":" + values.json() + ",\"type\":" + (n ? "[\"object\",\"null\"]" : "\"object\"") + "}", "map", n, values,
              null);
        }
        case 7:
          // A reference to the struct being built: allowed through a list or a nullable reference.
          if (within != null) {
            Ty self = new Ty("{\"$ref\":\"#/$defs/" + within + "\"}", "ref", false, null, within);
            return never || chance(50)
                ? new Ty("{\"items\":" + self.json() + ",\"type\":" + (n ? "[\"array\",\"null\"]" : "\"array\"") + "}", "list", n, self, null)
                : new Ty("{\"anyOf\":[" + self.json() + ",{\"type\":\"null\"}]}", "ref", true, null, within);
          }
          return ref(depth, n);
        default:
          return ref(depth, n);
      }
    }

    private Ty ref(int depth, boolean nullable) {
      String name;
      List<String> done = new ArrayList<>(shapes.keySet());
      if (!done.isEmpty() && chance(30)) {
        name = pick(done);
      } else if (chance(40)) {
        name = enumeration();
      } else {
        name = struct(depth - 1);
      }
      String ref = "{\"$ref\":\"#/$defs/" + name + "\"}";
      return new Ty(nullable ? "{\"anyOf\":[" + ref + ",{\"type\":\"null\"}]}" : ref, "ref", nullable, null, name);
    }

    private String enumeration() {
      String name = upper();
      Set<String> values = new HashSet<>();
      int count = 1 + random.nextInt(5);
      while (values.size() < count) {
        values.add(text(false));
      }
      StringJoiner list = new StringJoiner(",");
      values.forEach(v -> list.add(json(v)));
      defs.put(name, "{\"enum\":[" + list + "],\"type\":\"string\"}");
      shapes.put(name, new Def(null, null, new ArrayList<>(values)));
      return name;
    }

    private String struct(int depth) {
      String name = upper();
      Map<String, Ty> fields = new LinkedHashMap<>();
      Set<String> required = new HashSet<>();
      for (String field : lowerNames(random.nextInt(5))) {
        boolean optional = chance(30);
        Ty type = type(depth, optional, name);
        fields.put(field, type);
        if (!optional) {
          required.add(field);
        }
      }
      StringJoiner props = new StringJoiner(",");
      fields.forEach((field, type) -> props.add(json(field) + ":" + type.json()));
      StringJoiner req = new StringJoiner(",");
      required.forEach(r -> req.add(json(r)));
      defs.put(name, "{\"additionalProperties\":false,\"properties\":{" + props + "}" + (required.isEmpty() ? "" : ",\"required\":[" + req + "]")
          + ",\"type\":\"object\"}");
      shapes.put(name, new Def(fields, required, null));
      return name;
    }

    // ----- values -----

    private static final List<Long> INTEGERS = List.of(0L, 1L, -1L, 9_007_199_254_740_991L, -9_007_199_254_740_991L, 2_147_483_648L, 42L);
    private static final List<String> NUMBERS = List.of("0", "-0", "0.1", "1e21", "5e-324", "1.7976931348623157e308", "-2.5", "100", "1e-7", "123456789012345678");

    /** A random value of {@code type}, at most {@code depth} levels of lists and maps deep. */
    private String value(Ty type, int depth) {
      if (type.nullable() && chance(30)) {
        return "null";
      }
      switch (type.kind()) {
        case "boolean":
          return Boolean.toString(random.nextBoolean());
        case "integer":
          return Long.toString(chance(50) ? pick(INTEGERS) : random.nextInt());
        case "number":
          return chance(60) ? pick(NUMBERS) : Double.toString(random.nextDouble() * Math.pow(10, random.nextInt(40) - 20));
        case "string":
          return json(text());
        case "bytes": {
          byte[] bytes = new byte[random.nextInt(6)];
          random.nextBytes(bytes);
          return json(Base64.getEncoder().encodeToString(bytes));
        }
        case "list": {
          StringJoiner items = new StringJoiner(",", "[", "]");
          int count = depth <= 0 ? 0 : pick(List.of(0, 1, 1, 2, 3));
          for (int i = 0; i < count; i++) {
            String item = type.inner().nullable() && chance(50) ? "null" : value(type.inner(), depth - 1);
            if (item == null) {
              return "[]";
            }
            items.add(item);
          }
          return items.toString();
        }
        case "map": {
          StringJoiner members = new StringJoiner(",", "{", "}");
          Set<String> keys = new HashSet<>();
          int count = depth <= 0 ? 0 : pick(List.of(0, 1, 1, 2));
          for (int i = 0; i < count; i++) {
            String key = text();
            String item = type.inner().nullable() && chance(50) ? "null" : value(type.inner(), depth - 1);
            if (item == null) {
              return "{}";
            }
            if (keys.add(key)) {
              members.add(json(key) + ":" + item);
            }
          }
          return members.toString();
        }
        default: {
          Def def = shapes.get(type.ref());
          if (def.values() != null) {
            return json(pick(def.values()));
          }
          if (depth <= 0 && type.nullable()) {
            return "null";
          }
          // Every required field, and some of the others; null when a value cannot be made this deep.
          StringJoiner members = new StringJoiner(",", "{", "}");
          for (Map.Entry<String, Ty> field : def.fields().entrySet()) {
            boolean required = def.required().contains(field.getKey());
            if (required || (depth > 0 && chance(50))) {
              String v = depth <= -4 ? null : value(field.getValue(), depth - 1);
              if (v == null) {
                return null;
              }
              members.add(json(field.getKey()) + ":" + v);
            }
          }
          return members.toString();
        }
      }
    }

    // ----- the description -----

    private String method(String name) {
      StringJoiner params = new StringJoiner(",");
      for (String param : lowerNames(random.nextInt(6))) {
        Ty type = type(2 + random.nextInt(2), false, null);
        String defaultValue = chance(45) ? value(type, 3) : null;
        params.add("{" + (defaultValue == null ? "" : "\"default\":" + defaultValue + ",") + "\"name\":" + json(param) + ",\"schema\":" + type.json()
            + "}");
      }
      StringBuilder out = new StringBuilder("{\"name\":" + json(name) + ",\"params\":[" + params + "]");
      if (chance(70)) {
        out.append(",\"result\":").append(type(2, false, null).json());
      }
      if (chance(30)) {
        StringJoiner listed = new StringJoiner(",");
        Set<String> chosen = new HashSet<>();
        int count = 1 + random.nextInt(2);
        for (int i = 0; i < count; i++) {
          String error = !errors.isEmpty() && chance(40) ? pick(new ArrayList<>(errors.keySet())) : newError();
          if (chosen.add(error)) {
            listed.add(json(error));
          }
        }
        out.append(",\"errors\":[").append(listed).append("]");
      }
      return out.append("}").toString();
    }

    private String newError() {
      String name = upper();
      errors.put(name, chance(50) ? "{}" : "{\"details\":" + type(2, false, true, null).json() + "}");
      return name;
    }

    byte[] bytes() {
      StringJoiner methods = new StringJoiner(",");
      for (String name : lowerNames(1 + random.nextInt(4))) {
        methods.add(method(name));
      }
      StringBuilder raw = new StringBuilder("{\"format\":\"build.caravanserai.interface\",\"schemaVersion\":\"0.1.0\",\"version\":\"1.0.0\",\"name\":")
          .append(json(self)).append(",\"methods\":[").append(methods).append("]");
      if (!defs.isEmpty()) {
        StringJoiner d = new StringJoiner(",");
        defs.forEach((name, def) -> d.add(json(name) + ":" + def));
        raw.append(",\"$defs\":{").append(d).append("}");
      }
      if (!errors.isEmpty()) {
        StringJoiner e = new StringJoiner(",");
        errors.forEach((name, error) -> e.add(json(name) + ":" + error));
        raw.append(",\"errors\":{").append(e).append("}");
      }
      raw.append("}");
      try {
        byte[] bytes = Descriptions.format(raw.toString().getBytes(StandardCharsets.UTF_8));
        Descriptions.read(bytes);
        return bytes;
      } catch (DescriptionException e) {
        throw new AssertionError("the test made an invalid description: " + e.getMessage() + "\n" + raw, e);
      }
    }
  }
}
