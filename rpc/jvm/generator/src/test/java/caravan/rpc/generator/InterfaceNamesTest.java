package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.DeclaredError;
import caravan.rpc.description.Description;
import caravan.rpc.description.Descriptions;
import caravan.rpc.description.Method;
import caravan.rpc.description.NamedType;
import caravan.rpc.description.Param;
import caravan.rpc.description.ScalarKind;
import caravan.rpc.description.Type;
import caravan.rpc.json.JsonValue;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The interface's own name never changes what a name in the file means. One description, with an
 * enum, a struct, errors with and without details, and defaults of each kind that names a type, is
 * generated under every interface name that is a generated member or helper, a type the file
 * writes, a name a supertype of a nested type brings in, or one of the description's own names,
 * and each file is compiled at {@code --release 17} with every warning an error, in both bindings.
 */
class InterfaceNamesTest {
  @TempDir
  Path work;

  /** Interface names that could meet a name the generated file writes or inherits. */
  static final List<String> NAMES = List.of(
      // The generated handle, helpers and plumbing types.
      "WAGON", "Provider", "Blocking", "PaintArgs", "PaintInput", "WagonArgs", "WagonInput", "CODE",
      // The description's own names.
      "Color", "Point", "Failure", "Oops",
      // Member types and names supertypes bring in: Enum, Record, Object, the runtime's errors.
      "EnumDesc", "Enum", "Record", "Object", "Throwable", "RuntimeException", "Exception", "Error",
      // Types the file writes in full, from java. and caravan.
      "String", "Long", "Double", "Boolean", "Void", "List", "Map", "Optional", "Objects", "Arrays", "Override", "CompletableFuture",
      "CompletionStage", "Opt", "CallContext", "Caravan", "Wagon", "Caller", "Plumbing", "Invoker", "LocalCall", "Handles", "RpcError",
      "RpcRemoteError", "RpcDeclaredError", "RpcContractError",
      // Other names of java.lang a reader might expect to matter.
      "Class", "System", "Integer", "Character", "Number", "Iterable", "Comparable", "Cloneable", "Deprecated", "SafeVarargs",
      "FunctionalInterface", "SuppressWarnings", "Thread", "Module", "Package", "StackWalker", "Math");

  private static final Type INTEGER = new Type.Scalar(ScalarKind.INTEGER, false);
  private static final Type NUMBER = new Type.Scalar(ScalarKind.NUMBER, false);

  /** The one description shape, named {@code name}. */
  static Description shape(String name) {
    Type color = new Type.Ref("Color", false);
    Type point = new Type.Ref("Point", false);
    Map<String, NamedType> types = new TreeMap<>();
    types.put("Color", new NamedType.Enumeration(List.of("blue", "red")));
    types.put("Point", new NamedType.Struct(List.of(
        new NamedType.Field("c", color, true),
        new NamedType.Field("next", new Type.Ref("Point", true), false),
        new NamedType.Field("x", INTEGER, true))));
    Map<String, DeclaredError> errors = new TreeMap<>();
    errors.put("Failure", new DeclaredError(Optional.of(point)));
    errors.put("Oops", DeclaredError.withoutDetails());
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("c", new JsonValue.StringValue("blue"));
    members.put("x", JsonValue.NumberValue.of(1));
    Method paint = new Method("paint", List.of(
        new Param("c", color, Optional.empty()),
        new Param("d", color, Optional.of(new JsonValue.StringValue("red"))),
        new Param("p", point, Optional.of(new JsonValue.ObjectValue(members))),
        new Param("points", new Type.ListOf(point, false), Optional.of(new JsonValue.ArrayValue(List.of(new JsonValue.ObjectValue(members))))),
        new Param("ratio", NUMBER, Optional.of(JsonValue.NumberValue.of(0.1)))),
        Optional.of(color), List.of("Failure", "Oops"));
    Method wagon = new Method("wagon", List.of(new Param("w", point, Optional.empty())), Optional.of(point), List.of());
    return new Description(name, "1.0.0", List.of(paint, wagon), errors, types);
  }

  @Test
  void everyInterfaceNameCompilesInBothBindings() throws Exception {
    for (boolean caller : List.of(false, true)) {
      Map<String, String> sources = new LinkedHashMap<>();
      for (int i = 0; i < NAMES.size(); i++) {
        String name = NAMES.get(i);
        byte[] bytes = Descriptions.write(shape(name));
        String pkg = "named" + (char) ('a' + i / 26) + (char) ('a' + i % 26);
        sources.put(pkg + "/" + name + ".java", JavaFile.write(Files2.read(bytes), bytes, new JavaFile.Options(pkg, caller, "shape.interface.json")));
      }
      Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), sources);
      assertTrue(result.success(), (caller ? "caller" : "provider") + " bindings do not compile:\n" + result.diagnostics());
      assertEquals("", result.diagnostics(), "warnings");
      System.out.println("interface names: " + NAMES.size() + " " + (caller ? "caller" : "provider") + " bindings compile");
    }
  }

  @Test
  void theFileNeverQualifiesByTheInterfacesName() {
    byte[] bytes = Descriptions.write(shape("WAGON"));
    String text = JavaFile.write(Files2.read(bytes), bytes, new JavaFile.Options("n", false, "shape.interface.json"));
    String body = text.substring(text.indexOf("public interface WAGON {") + "public interface WAGON {".length());
    assertTrue(!body.contains("WAGON.") && !body.contains("WAGON::"), "the interface's name qualifies a name");
  }
}
