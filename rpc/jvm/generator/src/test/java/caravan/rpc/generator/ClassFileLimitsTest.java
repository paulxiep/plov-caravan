package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.Descriptions;
import caravan.rpc.description.ReadDescription;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.lang.reflect.Modifier;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.StringJoiner;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a class file holds that a valid description does not bound: a string constant, a member's
 * descriptor and its generic signature, each at most 65,535 bytes. A long text is written in
 * pieces; a declaration whose descriptor or signature one constant cannot hold is refused by name
 * before anything is written. The edges are compiled at {@code --release 17} on the JDK the tests
 * run on, and the declarations one byte past them are refused.
 */
class ClassFileLimitsTest {
  @TempDir
  Path work;

  private static byte[] describe(String self, String methods, String defs) {
    String raw = "{\"format\":\"build.caravanserai.interface\",\"schemaVersion\":\"0.1.0\",\"version\":\"1.0.0\",\"name\":\"" + self + "\",\"methods\":["
        + methods + "]" + defs + "}";
    byte[] bytes = Descriptions.format(raw.getBytes(StandardCharsets.UTF_8));
    Descriptions.read(bytes);
    return bytes;
  }

  /** A list nested {@code depth} times around a string. */
  private static String list(int depth) {
    String type = "{\"type\":\"string\"}";
    for (int j = 0; j < depth; j++) {
      type = "{\"type\":\"array\",\"items\":" + type + "}";
    }
    return type;
  }

  /** The named type {@code Row}: a struct of the fields given as name to type, every one required. */
  private static String row(Map<String, String> fields) {
    StringJoiner names = new StringJoiner(",");
    StringJoiner props = new StringJoiner(",");
    fields.forEach((name, type) -> {
      names.add("\"" + name + "\"");
      props.add("\"" + name + "\":" + type);
    });
    return "\"Row\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{" + props + "},\"required\":[" + names + "]}";
  }

  /** {@code count} required fields of {@code type}, named from {@code prefix}. */
  private static void fields(Map<String, String> into, String prefix, int count, String type) {
    for (int i = 0; i < count; i++) {
      into.put(prefix + String.format("%03d", i), type);
    }
  }

  private static final String GET_ROW = "{\"name\":\"get\",\"params\":[],\"result\":{\"$ref\":\"#/$defs/Row\"}}";

  private Javac.Result compile(String file, String text) throws IOException {
    Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), Map.of(file, text));
    assertTrue(result.success(), file + " does not compile:\n" + result.diagnostics().substring(0, Math.min(2000, result.diagnostics().length())));
    assertEquals("", result.diagnostics(), "warnings");
    return result;
  }

  private static String generate(byte[] bytes, String pkg, boolean caller) {
    ReadDescription read = Files2.read(bytes);
    return JavaFile.write(read, bytes, new JavaFile.Options(pkg, caller, read.description().name().toLowerCase() + ".interface.json"));
  }

  private static Refusal refused(byte[] bytes, String pkg, boolean caller) {
    ReadDescription read = Files2.read(bytes);
    return assertThrows(Refusal.class, () -> JavaFile.write(read, bytes, new JavaFile.Options(pkg, caller, "x.interface.json")));
  }

  // ----- a wire name past one constant, and a wide struct shallow and deep -----

  static byte[] wireMethod() {
    return describe("WireMethod", "{\"name\":\"x" + "_".repeat(65_535) + "\",\"params\":[]}", "");
  }

  static byte[] wireParam() {
    return describe("WireParam", "{\"name\":\"run\",\"params\":[{\"name\":\"x" + "_".repeat(65_535) + "\",\"schema\":{\"type\":\"string\"}}]}", "");
  }

  static byte[] rowOf(String self, int count, int depth) {
    Map<String, String> row = new java.util.LinkedHashMap<>();
    fields(row, "a", count, list(depth));
    return describe(self, GET_ROW, ",\"$defs\":{" + row(row) + "}");
  }

  @Test
  void aWireNameLongerThanOneConstantIsWrittenInPiecesAndCompiles() throws IOException {
    for (boolean caller : new boolean[] {false, true}) {
      for (byte[] bytes : List.of(wireMethod(), wireParam())) {
        String self = Files2.read(bytes).description().name();
        String text = generate(bytes, "edges", caller);
        assertTrue(text.contains("caravan.rpc.generated.Plumbing.text(\"x"), "the wire name is not written in pieces");
        compile("edges/" + self + ".java", text);
        System.out.println("class-file limits: " + self + (caller ? " caller" : " provider") + " compiles, " + text.length() + " characters");
      }
    }
  }

  @Test
  void aShallowWideStructCompilesAndADeepOneIsRefusedByName() throws IOException {
    for (boolean caller : new boolean[] {false, true}) {
      compile("edges/ShortSignature.java", generate(rowOf("ShortSignature", 230, 1), "edges", caller));
      Refusal refusal = refused(rowOf("LongSignature", 230, 17), "edges", caller);
      assertEquals("the named type Row: its constructor would have a generic signature of 74523 bytes; one class-file constant holds at most 65535",
          refusal.getMessage());
      System.out.println("class-file limits: LongSignature refused: " + refusal.getMessage());
    }
  }

  // ----- the edges, computed -----

  /** The bytes of {@code L…;} for a list nested {@code depth} times around a string, in a generic signature. */
  private static int listSignature(int depth) {
    return depth * "Ljava/util/List<".length() + "Ljava/lang/String;".length() + depth * ">;".length();
  }

  /**
   * {@code Row} whose canonical constructor has a generic signature of exactly {@code bytes} bytes:
   * lists 30 deep, then strings (18 bytes) and booleans ({@code Z}, one byte) to fill it.
   */
  private static byte[] rowWithSignature(int bytes) {
    int body = bytes - "()V".length();
    int lists = body / listSignature(30);
    int rest = body - lists * listSignature(30);
    Map<String, String> row = new java.util.LinkedHashMap<>();
    fields(row, "a", lists, list(30));
    fields(row, "b", rest / 18, "{\"type\":\"string\"}");
    fields(row, "c", rest % 18, "{\"type\":\"boolean\"}");
    return describe("Edge", GET_ROW, ",\"$defs\":{" + row(row) + "}");
  }

  @Test
  void aSignatureOfExactly65535BytesCompilesAndOneByteMoreIsRefused() throws IOException {
    for (boolean caller : new boolean[] {false, true}) {
      String text = generate(rowWithSignature(65_535), "edges", caller);
      compile("edges/Edge.java", text);
      Refusal refusal = refused(rowWithSignature(65_536), "edges", caller);
      assertEquals("the named type Row: its constructor would have a generic signature of 65536 bytes; one class-file constant holds at most 65535",
          refusal.getMessage());
      System.out.println("class-file limits: a signature of 65535 bytes compiles; " + refusal.getMessage());
    }
  }

  /** A package of two segments of 200 characters: every reference to a nested type then takes 413 bytes in a descriptor. */
  private static final String LONG_PACKAGE = "p".repeat(199) + "1." + "q".repeat(199) + "2";

  /**
   * {@code Row} whose canonical constructor has a descriptor of exactly {@code bytes} bytes in
   * {@link #LONG_PACKAGE}: references to the enum {@code Kind}, then strings and booleans.
   */
  private static byte[] rowWithDescriptor(int bytes) {
    int reference = ("L" + LONG_PACKAGE.replace('.', '/') + "/Edge$Kind;").length();
    int body = bytes - "()V".length();
    int kinds = body / reference;
    int rest = body - kinds * reference;
    Map<String, String> row = new java.util.LinkedHashMap<>();
    fields(row, "a", kinds, "{\"$ref\":\"#/$defs/Kind\"}");
    fields(row, "b", rest / 18, "{\"type\":\"string\"}");
    fields(row, "c", rest % 18, "{\"type\":\"boolean\"}");
    return describe("Edge", GET_ROW, ",\"$defs\":{\"Kind\":{\"type\":\"string\",\"enum\":[\"a\"]}," + row(row) + "}");
  }

  @Test
  void aDescriptorOfExactly65535BytesWithItsPackageCompilesAndOneByteMoreIsRefused() throws IOException {
    for (boolean caller : new boolean[] {false, true}) {
      String text = generate(rowWithDescriptor(65_535), LONG_PACKAGE, caller);
      compile(LONG_PACKAGE.replace('.', '/') + "/Edge.java", text);
      Refusal refusal = refused(rowWithDescriptor(65_536), LONG_PACKAGE, caller);
      assertEquals("the named type Row: its constructor would have a JVM descriptor of 65536 bytes; one class-file constant holds at most 65535",
          refusal.getMessage());
      // The same description in a short package is far from the limit.
      generate(rowWithDescriptor(65_536), "edges", caller);
      System.out.println("class-file limits: a descriptor of 65535 bytes compiles; " + refusal.getMessage());
    }
  }

  @Test
  void aMethodsArgumentsAreBudgetedInTheirConstructorAndTheirOfMethod() {
    // One method whose 230 parameters, lists 17 deep, give its arguments record a signature past the limit.
    StringJoiner params = new StringJoiner(",");
    for (int i = 0; i < 230; i++) {
      params.add("{\"name\":\"a" + String.format("%03d", i) + "\",\"schema\":" + list(17) + "}");
    }
    byte[] bytes = describe("Wide", "{\"name\":\"put\",\"params\":[" + params + "]}", "");
    Refusal refusal = refused(bytes, "edges", true);
    assertTrue(refusal.getMessage().startsWith("the arguments of method put: its member of would have a generic signature of "), refusal.getMessage());
  }

  // ----- a refused description among valid ones -----

  private record Run(int status, String said) {}

  private static Run run(String... args) {
    ByteArrayOutputStream err = new ByteArrayOutputStream();
    int status = Generate.run(List.of(args), new PrintStream(err, true, StandardCharsets.UTF_8), FileOps.REAL);
    return new Run(status, err.toString(StandardCharsets.UTF_8));
  }

  @Test
  void aRefusedDescriptionAfterAValidOneWritesNothing() throws IOException {
    Path orders = Files.createDirectories(work.resolve("orders"));
    Path billing = orders.resolve("billing.interface.json");
    Files.write(billing, Files2.bytes(Files2.BILLING));
    Path wide = orders.resolve("longsignature.interface.json");
    Files.write(wide, rowOf("LongSignature", 230, 17));
    String reason = wide + ": the named type Row: its constructor would have a generic signature of 74523 bytes";

    // Nothing there yet: nothing is written, and the check says the same.
    Map<String, String> before = Files2.snapshot(work);
    for (String mode : List.of("generate", "check")) {
      Run refused = mode.equals("check") ? run("generate", "--check", billing.toString(), wide.toString()) : run("generate", billing.toString(), wide.toString());
      assertEquals(1, refused.status(), mode);
      assertTrue(refused.said().contains(reason), refused.said());
      assertEquals(before, Files2.snapshot(work), mode + " wrote");
      assertFalse(Files.exists(orders.resolve("Billing.java")), mode);
    }

    // A file generated before from other bytes keeps its bytes.
    assertEquals(0, run("generate", billing.toString()).status());
    byte[] original = Files.readAllBytes(orders.resolve("Billing.java"));
    Files.writeString(billing, Files2.text(billing).replace("\"default\": \"EUR\"", "\"default\": \"USD\""), StandardCharsets.UTF_8);
    before = Files2.snapshot(work);
    for (String mode : List.of("generate", "check")) {
      Run refused = mode.equals("check") ? run("generate", "--check", billing.toString(), wide.toString()) : run("generate", billing.toString(), wide.toString());
      assertEquals(1, refused.status(), mode);
      assertTrue(refused.said().contains(reason), refused.said());
      assertEquals(before, Files2.snapshot(work), mode + " wrote");
      assertTrue(java.util.Arrays.equals(original, Files.readAllBytes(orders.resolve("Billing.java"))), mode);
      System.out.println("class-file limits: " + mode + " -> " + refused.status() + " | " + refused.said().trim().replace("\n", " | ").replace(work.toString(), "<tmp>"));
    }
  }

  // ----- one writer of strings -----

  @Test
  void theBodyWritesStringsOnlyThroughTheWriterThatSplitsThem() throws Exception {
    // The literal itself cannot be called from outside JavaText.
    assertTrue(Modifier.isPrivate(JavaText.class.getDeclaredMethod("literal", String.class).getModifiers()));
    // The class that writes the file has no other way to put a quotation mark into it.
    Path sources = Path.of("src/main/java/caravan/rpc/generator");
    for (String name : List.of("JavaFile.java", "Command.java", "Header.java", "Packages.java", "Generate.java", "NestedNames.java", "JavaNames.java")) {
      String text = Files.readString(sources.resolve(name), StandardCharsets.UTF_8);
      for (String forbidden : List.of("\\\"", "'\"'", "\\u0022", "(char) 34", "\\042")) {
        assertFalse(text.contains(forbidden), name + " writes a quotation mark by " + forbidden);
      }
    }
  }
}
