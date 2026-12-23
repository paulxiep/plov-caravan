package caravan.rpc.generator;

import caravan.rpc.description.Descriptions;
import caravan.rpc.description.ReadDescription;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.json.JsonValue;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.TreeMap;
import java.util.stream.Stream;

/**
 * Files the tests read: the repository's shared cases, read where they are (the module sits at
 * {@code rpc/jvm/generator}, so the repository is three levels up), and the fixtures among the
 * test resources.
 */
final class Files2 {
  private Files2() {}

  static final Path ROOT = locate();
  static final Path BILLING = ROOT.resolve("conformance/consumers/typescript/billing.interface.json");
  static final Path JAVA_HEADS = ROOT.resolve("testdata/wagons/java-heads.json");
  static final Path FIXTURES = Path.of("src/test/resources/fixtures").toAbsolutePath();

  private static Path locate() {
    Path module = Path.of(System.getProperty("user.dir")).toAbsolutePath().normalize();
    Path root = module.resolve("../../..").normalize();
    if (!Files.isRegularFile(root.resolve("wire/interface.md"))) {
      throw new IllegalStateException("the tests run in " + module + ", which is not rpc/jvm/generator of the repository");
    }
    return root;
  }

  static byte[] bytes(Path path) {
    try {
      return Files.readAllBytes(path);
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  static String text(Path path) {
    return new String(bytes(path), StandardCharsets.UTF_8);
  }

  static void write(Path path, String text) {
    write(path, text.getBytes(StandardCharsets.UTF_8));
  }

  static void write(Path path, byte[] bytes) {
    try {
      Files.createDirectories(path.getParent());
      Files.write(path, bytes);
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  static JsonValue json(Path path) {
    JsonReader.Result result = JsonReader.parse(bytes(path), 256);
    if (!(result instanceof JsonReader.Parsed)) {
      throw new IllegalStateException(path + " is not JSON: " + result);
    }
    JsonNode node = ((JsonReader.Parsed) result).value();
    return node.toValue();
  }

  static ReadDescription read(byte[] bytes) {
    return Descriptions.read(bytes);
  }

  /** Every regular file under {@code dir}, by its path from {@code dir}, with its bytes: a picture to compare. */
  static Map<String, String> snapshot(Path dir) {
    Map<String, String> out = new TreeMap<>();
    try (Stream<Path> files = Files.walk(dir)) {
      files.forEach(p -> {
        String key = dir.relativize(p).toString().replace('\\', '/');
        if (Files.isSymbolicLink(p)) {
          out.put(key, "link");
        } else if (Files.isRegularFile(p)) {
          out.put(key, Descriptions.digest(bytes(p)));
        } else {
          out.put(key + "/", "directory");
        }
      });
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
    return out;
  }
}
