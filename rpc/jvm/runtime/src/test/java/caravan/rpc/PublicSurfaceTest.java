package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.Descriptions;
import caravan.rpc.description.Param;
import caravan.rpc.json.JsonValue;
import java.io.IOException;
import java.lang.reflect.Constructor;
import java.lang.reflect.Executable;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.lang.reflect.Parameter;
import java.lang.reflect.Type;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;

/**
 * The supported surface: what an application can reach from the public types outside {@code
 * caravan.rpc.internal}. No public or protected member of such a type names a type of the internal
 * package, in its parameters, its result, its fields or their type arguments; and a description's
 * defaults are the public JSON value model, with no default and a {@code null} default apart.
 */
class PublicSurfaceTest {
  /** Every class compiled from the runtime's main sources. */
  private static List<Class<?>> runtimeClasses() throws IOException, URISyntaxException, ClassNotFoundException {
    Path root = Path.of(Caravan.class.getProtectionDomain().getCodeSource().getLocation().toURI());
    List<Class<?>> out = new ArrayList<>();
    try (Stream<Path> files = Files.walk(root)) {
      for (Path file : (Iterable<Path>) files.filter(p -> p.toString().endsWith(".class"))::iterator) {
        String name = root.relativize(file).toString().replace('\\', '/').replace('/', '.');
        name = name.substring(0, name.length() - ".class".length());
        if (!name.endsWith("package-info")) {
          out.add(Class.forName(name, false, PublicSurfaceTest.class.getClassLoader()));
        }
      }
    }
    return out;
  }

  private static boolean visible(int modifiers) {
    return Modifier.isPublic(modifiers) || Modifier.isProtected(modifiers);
  }

  private static boolean supported(Class<?> type) {
    for (Class<?> c = type; c != null; c = c.getEnclosingClass()) {
      if (!Modifier.isPublic(c.getModifiers())) {
        return false;
      }
    }
    return !type.getPackageName().startsWith("caravan.rpc.internal");
  }

  private static void check(String where, Type type, List<String> leaks) {
    if (type.getTypeName().contains("caravan.rpc.internal.")) {
      leaks.add(where + ": " + type.getTypeName());
    }
  }

  @Test
  void noSupportedTypeShowsAnInternalOne() throws Exception {
    List<String> leaks = new ArrayList<>();
    int types = 0;
    for (Class<?> c : runtimeClasses()) {
      if (!supported(c)) {
        continue;
      }
      types++;
      if (c.getGenericSuperclass() != null) {
        check(c.getName() + " extends", c.getGenericSuperclass(), leaks);
      }
      for (Type i : c.getGenericInterfaces()) {
        check(c.getName() + " implements", i, leaks);
      }
      List<Executable> members = new ArrayList<>(List.of(c.getDeclaredMethods()));
      members.addAll(List.of(c.getDeclaredConstructors()));
      for (Executable member : members) {
        if (!visible(member.getModifiers()) || member.isSynthetic()) {
          continue;
        }
        String where = c.getName() + "." + member.getName();
        for (Parameter parameter : member.getParameters()) {
          check(where + "(" + parameter.getName() + ")", parameter.getParameterizedType(), leaks);
        }
        if (member instanceof Method) {
          check(where + " returns", ((Method) member).getGenericReturnType(), leaks);
        }
        for (Type thrown : member.getGenericExceptionTypes()) {
          check(where + " throws", thrown, leaks);
        }
      }
      for (Field field : c.getDeclaredFields()) {
        if (visible(field.getModifiers()) && !field.isSynthetic()) {
          check(c.getName() + "." + field.getName(), field.getGenericType(), leaks);
        }
      }
    }
    System.out.println("public surface: " + types + " supported types, " + leaks.size() + " showing an internal type");
    assertEquals(List.of(), leaks);
    assertTrue(types > 20, "too few types found: " + types);
    Constructor<Param> canonical = Param.class.getDeclaredConstructor(String.class, caravan.rpc.description.Type.class, Optional.class);
    assertEquals("java.util.Optional<caravan.rpc.json.JsonValue>", canonical.getGenericParameterTypes()[2].getTypeName());
  }

  @Test
  void aPublicNumberIsFiniteAndItsTokenDenotesItsValue() {
    // No constructor: a token and a value cannot be given apart, so ("1", 2.0) and ("bad", 2.0) cannot be made.
    assertEquals(0, JsonValue.NumberValue.class.getConstructors().length);
    for (Constructor<?> c : JsonValue.NumberValue.class.getDeclaredConstructors()) {
      assertTrue(Modifier.isPrivate(c.getModifiers()), c.toString());
    }
    assertEquals(List.of(), java.util.Arrays.stream(JsonValue.NumberValue.class.getMethods())
        .filter(m -> Modifier.isStatic(m.getModifiers()) && m.getReturnType() == JsonValue.NumberValue.class && m.getParameterCount() > 1)
        .map(Method::toString).toList(), "a factory that takes a token and a value");
    for (String bad : List.of("bad", "NaN", "Infinity", "-Infinity", "1e309", "-1e309", "01", "1.", ".5", "+1", "1e", " 1", "0x10", "")) {
      assertThrows(IllegalArgumentException.class, () -> JsonValue.NumberValue.parse(bad), bad);
    }
    for (double bad : new double[] {Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY}) {
      assertThrows(IllegalArgumentException.class, () -> JsonValue.NumberValue.of(bad));
    }
    // A token is kept as written, and its value comes from it.
    assertEquals(1.0, JsonValue.NumberValue.parse("1").value());
    assertEquals("1.0", JsonValue.NumberValue.parse("1.0").text());
    assertEquals(1.0, JsonValue.NumberValue.parse("1.0").value());
    assertTrue(!JsonValue.NumberValue.parse("1.0").equals(JsonValue.NumberValue.parse("1")), "two spellings are two numbers");
    assertEquals(0.1, JsonValue.NumberValue.parse("1e-1").value());
    assertEquals(JsonValue.NumberValue.parse("2"), JsonValue.NumberValue.of(2.0));
    assertEquals("9007199254740993", JsonValue.NumberValue.of(9_007_199_254_740_993L).text());
    // Signed zero: of(-0.0) is the number 0, as JSON writes it; the token -0 keeps its spelling and its sign.
    JsonValue.NumberValue zero = JsonValue.NumberValue.of(-0.0);
    assertEquals("0", zero.text());
    assertEquals(0, Double.compare(0.0, zero.value()));
    assertEquals(JsonValue.NumberValue.of(0.0), zero);
    JsonValue.NumberValue negativeZero = JsonValue.NumberValue.parse("-0");
    assertEquals("-0", negativeZero.text());
    assertEquals(0, Double.compare(-0.0, negativeZero.value()));
    System.out.println("public numbers: " + zero + "; " + negativeZero + "; " + JsonValue.NumberValue.parse("1.0"));
  }

  @Test
  void noDefaultAndANullDefaultStayApart() {
    String raw = "{\"format\":\"build.caravanserai.interface\",\"schemaVersion\":\"0.1.0\",\"version\":\"1.0.0\",\"name\":\"N\",\"methods\":[{\"name\":\"m\","
        + "\"params\":[{\"name\":\"absent\",\"schema\":{\"type\":[\"string\",\"null\"]}},{\"name\":\"empty\",\"default\":null,\"schema\":{\"type\":"
        + "[\"string\",\"null\"]}},{\"name\":\"list\",\"default\":[null,{\"k\":1.5}],\"schema\":{\"type\":\"array\",\"items\":{\"type\":[\"object\","
        + "\"null\"],\"additionalProperties\":{\"type\":\"number\"}}}}]}]}";
    byte[] bytes = Descriptions.format(raw.getBytes(StandardCharsets.UTF_8));
    List<Param> params = Descriptions.read(bytes).description().methods().get(0).params();
    assertEquals(Optional.empty(), params.get(0).defaultValue());
    assertEquals(Optional.of(JsonValue.NullValue.NULL), params.get(1).defaultValue());
    assertEquals(Optional.of(new JsonValue.ArrayValue(List.of(JsonValue.NullValue.NULL, new JsonValue.ObjectValue(Map.of("k",
        JsonValue.NumberValue.parse("1.5")))))), params.get(2).defaultValue());
    // The model is immutable: what it was made from can change, it does not.
    List<JsonValue> items = new ArrayList<>(List.of(JsonValue.NullValue.NULL));
    JsonValue.ArrayValue array = new JsonValue.ArrayValue(items);
    items.add(JsonValue.BooleanValue.TRUE);
    assertEquals(1, array.items().size());
    assertEquals(JsonValue.NumberValue.of(0.1), JsonValue.NumberValue.parse("0.1"));
  }
}
