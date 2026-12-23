package caravan.rpc;

import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.JsonRules;
import caravan.rpc.json.JsonValue;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.stream.Stream;

/**
 * The repository's shared case files, read where they are (never copied): the module sits at
 * {@code rpc/jvm/runtime}, so the repository is three levels up from the directory the tests run
 * in.
 */
public final class Repository {
  private Repository() {}

  /** The repository's root directory. */
  public static final Path ROOT = locate();

  public static final Path CANONICAL = ROOT.resolve("conformance/wire/testdata/canonical");
  public static final Path SCHEMA_FIXTURES = ROOT.resolve("testdata/interface/schema");
  public static final Path SEMANTIC_FIXTURES = ROOT.resolve("testdata/interface/semantic");
  public static final Path KIT_DESCRIPTIONS = ROOT.resolve("conformance/testdata/descriptions");
  public static final Path NUMBER_SPELLINGS = ROOT.resolve("testdata/interface/number-spellings.txt");

  private static Path locate() {
    Path module = Path.of(System.getProperty("user.dir")).toAbsolutePath().normalize();
    Path root = module.resolve("../../..").normalize();
    if (!Files.isRegularFile(root.resolve("wire/interface.md"))) {
      throw new IllegalStateException("the tests run in " + module + ", which is not rpc/jvm/runtime of the repository");
    }
    return root;
  }

  public static byte[] bytes(Path path) {
    try {
      return Files.readAllBytes(path);
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  /** The names of the files in {@code dir}, sorted. */
  public static List<String> names(Path dir) {
    try (Stream<Path> files = Files.list(dir)) {
      List<String> out = new ArrayList<>();
      files.filter(Files::isRegularFile).forEach(p -> out.add(p.getFileName().toString()));
      out.sort(String::compareTo);
      return out;
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  /** A JSON file of expectations, read with the SDK's own reader and refused if it breaks a rule. */
  public static JsonValue.ObjectValue json(Path path) {
    JsonReader.Result result = JsonReader.parse(bytes(path), 256);
    if (!(result instanceof JsonReader.Parsed)) {
      throw new IllegalStateException(path + " is not JSON: " + result);
    }
    JsonNode node = ((JsonReader.Parsed) result).value();
    if (JsonRules.firstBreak(node).isPresent()) {
      throw new IllegalStateException(path + " breaks a rule of JSON text: " + JsonRules.firstBreak(node).get());
    }
    return (JsonValue.ObjectValue) node.toValue();
  }

  /** The text of a string member. */
  public static String string(JsonValue.ObjectValue object, String name) {
    JsonValue value = object.members().get(name);
    return value instanceof JsonValue.StringValue ? ((JsonValue.StringValue) value).value() : null;
  }

  /** The value of an integer member. */
  public static int integer(JsonValue.ObjectValue object, String name) {
    return (int) ((JsonValue.NumberValue) object.members().get(name)).value();
  }
}
