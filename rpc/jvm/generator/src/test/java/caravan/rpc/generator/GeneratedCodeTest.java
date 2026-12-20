package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.DescriptionException;
import caravan.rpc.description.ReadDescription;
import java.io.IOException;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Generated files compiled in process at {@code --release 17} with every lint warning an error,
 * together with author code that implements and calls them; and the calls made in process.
 */
class GeneratedCodeTest {
  @TempDir
  Path work;

  private static final Path AUTHORS = Path.of("src/test/resources/authors").toAbsolutePath();

  static String generate(Path description, String packageName, boolean caller) {
    byte[] bytes = Files2.bytes(description);
    ReadDescription read = Files2.read(bytes);
    return JavaFile.write(read, bytes, new JavaFile.Options(packageName, caller, description.getFileName().toString()));
  }

  /** The author sources under {@code authors/<set>}, by their path from it; files ending {@code .java} only. */
  private static Map<String, String> authors(String set) throws IOException {
    Map<String, String> out = new LinkedHashMap<>();
    Path dir = AUTHORS.resolve(set);
    try (Stream<Path> files = Files.walk(dir)) {
      for (Path file : (Iterable<Path>) files.filter(p -> p.toString().endsWith(".java"))::iterator) {
        out.put(dir.relativize(file).toString().replace('\\', '/'), Files2.text(file));
      }
    }
    return out;
  }

  private Javac.Result compile(Map<String, String> sources) throws IOException {
    Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), sources);
    assertTrue(result.success(), "does not compile:\n" + result.diagnostics());
    assertEquals("", result.diagnostics(), "warnings");
    return result;
  }

  @SuppressWarnings("unchecked")
  private static <T> T call(Javac.Result result, String className, String method) throws Exception {
    try (URLClassLoader loader = result.loader()) {
      return (T) loader.loadClass(className).getMethod(method).invoke(null);
    }
  }

  @Test
  void theChargeDescriptionCompilesAndCallsAJavaProviderInProcess() throws Exception {
    Map<String, String> sources = authors("billing");
    sources.put("orders/Billing.java", generate(Files2.BILLING, "orders", false));
    Javac.Result result = compile(sources);
    List<String> log = call(result, "orders.Scenario", "run");
    log.forEach(line -> System.out.println("billing: " + line));
    assertEquals(List.of(
        "no provider: no-provider status 0",
        "defaults: r1 250 EUR/0 document null",
        "given: r2 USD/3 document [1, 2, 3]",
        "declined: CardDeclined card declined insufficient funds",
        "declined async: CardDeclined CardDeclined insufficient funds",
        "refunded: r1",
        "refund twice: NotFound no receipt r1",
        "null arguments: bad-argument status 0",
        "remote client: caravan-rpc: Billing: a client for a remote peer (http://127.0.0.1:9) is not built in this version of the SDK;"
            + " only calls to a provider in this process are",
        "executions: 6",
        "handle: Wagon[Billing@2.0.0] billing.interface.json true"), log);
  }

  @Test
  void aLocalCallFollowsTheProvidersStage() throws Exception {
    Map<String, String> sources = authors("billing");
    sources.put("orders/Billing.java", generate(Files2.BILLING, "orders", false));
    Javac.Result result = compile(sources);
    List<String> log = call(result, "orders.Behaviors", "run");
    log.forEach(line -> System.out.println("behaviors: " + line));
    assertEquals(List.of(
        "cancel: caller cancelled true, provider stage cancelled true",
        "complete by hand: provider stage cancelled true, caller has by hand",
        "derived cancel: provider stage cancelled false, call done false",
        "derived cancel: call completes with later",
        "foreign stage: foreign",
        "thrown: java.lang.IllegalStateException: thrown by the provider",
        "thrown, blocking: thrown by the provider",
        "null stage: caravan-rpc: Billing.charge: the provider returned null, not a CompletionStage",
        "checked, blocking: java.io.IOException: a checked failure",
        "blocking interrupted: interrupted, interrupt status true, provider stage cancelled true"), log);
    String wrong = call(result, "orders.Behaviors", "wrongProvider");
    assertEquals("caravan-rpc: the provider of Billing is a java.lang.String, which does not implement orders.Billing$Provider", wrong);
  }

  @Test
  void aCallerBindingCannotBeProvidedAndHasNoClientYet() throws Exception {
    Map<String, String> sources = authors("callers");
    String caller = generate(Files2.BILLING, "callers", true);
    assertTrue(caller.startsWith("// Generated by caravan-rpc. Do not edit; run: caravan-rpc-generator generate --caller billing.interface.json\n"
        + "package callers;\n\n@caravan.rpc.generated.Caller({\"java\", \"billing.interface.json\", \"Billing\", \"2.0.0\", \"sha256:"));
    assertFalse(caller.contains("interface Provider"), "a caller binding has no provider interface");
    sources.put("callers/Billing.java", caller);
    Javac.Result result = compile(sources);
    String said = call(result, "callers.CallerScenario", "run");
    assertEquals("Caller[Billing@2.0.0]: caravan-rpc: Billing comes from a caller binding (generated with --caller), which calls a remote peer;"
        + " a client for a remote peer is not built in this version of the SDK", said);
    // Registering it as a provider does not compile: the handle of a caller binding is no Wagon.
    Map<String, String> refused = new LinkedHashMap<>();
    refused.put("callers/Billing.java", caller);
    refused.put("callers/ProvideCaller.java", Files2.text(AUTHORS.resolve("callers/ProvideCaller.java.txt")));
    Javac.Result attempt = Javac.compile(Files.createTempDirectory(work, "javac"), refused);
    assertFalse(attempt.success(), "providing a caller binding compiled");
    System.out.println("caller binding provided: javac says: " + attempt.diagnostics().lines().filter(l -> l.startsWith("ERROR")).findFirst().orElse(""));
    assertTrue(attempt.diagnostics().contains("provide"), attempt.diagnostics());
  }

  @Test
  void everyTypeAndDefaultReachesTheProvider() throws Exception {
    Map<String, String> sources = authors("types");
    sources.put("types/Types.java", generate(Files2.FIXTURES.resolve("types.interface.json"), "types", false));
    Javac.Result result = compile(sources);
    List<String> log = call(result, "types.TypesScenario", "run");
    log.forEach(line -> System.out.println("types: " + line));
    assertEquals(List.of(
        "result: null",
        "flag true count -9007199254740991 ratio 1.0E21 small 4.9E-324",
        "text exact true blob [65]",
        "maybe null maybe set 7 list [1, null, 3] empty [] map {10=1, 2=2}",
        "node Node[children=[Node[children=[], kind=BRANCH_x00002dNODE, name=c, parent=null, weight=null]], kind=LEAF, name=root, parent=null,"
            + " weight=null] kind BRANCH_x00002dNODE wire branch-node from wire LEAF",
        "given: maybe set null flag false kind LEAF list [null, 4]",
        "null for a parameter that is not nullable: d_text is not nullable; leave it out with Opt.absent() instead of giving null",
        "null required: text"), log);
  }

  @Test
  void theNamesFixturesCompileInBothBindingsAndAreUsedAsTheGuideSays() throws Exception {
    Map<String, String> sources = authors("names");
    sources.put("names/Billing.java", generate(Files2.FIXTURES.resolve("names-billing.interface.json"), "names", false));
    Javac.Result result = compile(sources);
    List<String> log = call(result, "names.UseNames", "run");
    log.forEach(line -> System.out.println("names: " + line));
    assertEquals(List.of(
        "charge: Record[caravan_=null, class_=45.0, doc=null, hashCode_=60, java_=jj, of_=true]",
        "defaults: Record[caravan_=null, class_=0.0, doc=null, hashCode_=6, java_=j, of_=false]",
        "class: ChargeArgs_[x=3]",
        "default: String[value=A_B] a-b a_b",
        "new: WAGON_[x=4]",
        "goto: Blocking 7",
        "record: ChargeInput",
        "all methods called"), log);
    for (String fixture : List.of("names-billing", "names-provider", "names-blocking", "names-chargeargs", "names-enum", "names-record", "types")) {
      for (boolean caller : List.of(false, true)) {
        String text = generate(Files2.FIXTURES.resolve(fixture + ".interface.json"), "fixtures", caller);
        String name = Files2.read(Files2.bytes(Files2.FIXTURES.resolve(fixture + ".interface.json"))).description().name();
        compile(Map.of("fixtures/" + name + ".java", text));
        System.out.println("names: " + fixture + (caller ? " caller" : " provider") + " binding compiles");
      }
    }
  }

  @Test
  void theNestedNamesOfTheCounterexamples() {
    assertTrue(generate(Files2.FIXTURES.resolve("names-provider.interface.json"), "n", false)
        .contains("  interface Provider_ {\n    java.util.concurrent.CompletionStage<java.lang.Void> charge(caravan.rpc.CallContext ctx, ChargeInput args);"));
    assertTrue(generate(Files2.FIXTURES.resolve("names-provider.interface.json"), "n", false).contains("  record Provider__(long x) {"));
    String blocking = generate(Files2.FIXTURES.resolve("names-blocking.interface.json"), "n", false);
    assertTrue(blocking.contains("  interface Blocking_ {") && blocking.contains("  final class Blocking__ extends caravan.rpc.RpcDeclaredError {")
        && blocking.contains("  record Provider_(long x) {"));
    String chargeArgs = generate(Files2.FIXTURES.resolve("names-chargeargs.interface.json"), "n", false);
    assertTrue(chargeArgs.contains("  record ChargeArgs_(ChargeArgs__ c) {") && chargeArgs.contains("  record ChargeArgs__(long x) {")
        && chargeArgs.contains("  record ChargeInput(ChargeArgs__ c) {") && chargeArgs.contains("  record ChargeInput_(long y) {"));
    String enums = generate(Files2.FIXTURES.resolve("names-enum.interface.json"), "n", false);
    for (String constant : List.of("x(\"\")", "x9(\"9\")", "x_(\"_\")", "__(\"__\")", "A_x00002dB(\"a-b\")", "A_B(\"a_b\")", "_x000041__x000042(\"A_B\")",
        "A_x000020B(\"a b\")", "IN_x00002dPROGRESS(\"in-progress\")", "X(\"x\")", "_x000058(\"X\")", "_x0000e9(\"\\u00e9\")",
        "_x01f600(\"\\ud83d\\ude00\")", "_x000000(\"\\000\")", "_x000057_x000049_x000052_x000045(\"WIRE\")", "WIRE(\"wire\")", "VALUES(\"values\")",
        "VALUE_x00004fF(\"valueOf\")", "_x000024WIRE(\"$wire\")", "CLASS(\"class\")", "_x00002a_x00002f(\"*/\")", "_x00005cU0041(\"\\\\u0041\")")) {
      assertTrue(enums.contains("    " + constant), constant);
    }
  }

  /**
   * Every contextual keyword of JLS 3.9, every Scala keyword Java does not reserve, and the
   * package-like names, as methods, parameters and fields: both bindings compile, and exactly the
   * names a Scala compiler reading the file as source refuses take {@code _} (the Scala check runs
   * with the consumers).
   */
  @Test
  void keywordsAsNamesCompileAndOnlyWhatScalaRefusesIsEscaped() throws Exception {
    Path description = Files2.FIXTURES.resolve("keywords.interface.json");
    for (boolean caller : List.of(false, true)) {
      String text = generate(description, "words", caller);
      compile(Map.of("words/Words.java", text));
      for (String escaped : List.of("sealed", "permits", "java", "caravan")) {
        assertTrue(text.contains(" " + escaped + "_(caravan.rpc.CallContext ctx, "), "method " + escaped);
        assertTrue(text.contains("java.lang.String " + escaped + "_"), "member " + escaped);
      }
      for (String kept : List.of("exports", "module", "open", "opens", "provides", "record", "requires", "to", "transitive", "uses", "var", "when",
          "with", "yield", "javax", "scala", "def", "given", "match", "object", "type", "val", "then", "trait")) {
        assertTrue(text.contains(" " + kept + "(caravan.rpc.CallContext ctx, "), "method " + kept);
        assertTrue(text.contains("java.lang.String " + kept + ",") || text.contains("java.lang.String " + kept + ")"), "member " + kept);
      }
    }
    System.out.println("keywords: both bindings compile; sealed, permits, java and caravan take _ as methods, sealed and permits as members");
  }

  @Test
  void duplicateNameIsTheFormatsOwnRefusal() {
    byte[] bytes = Files2.bytes(Files2.FIXTURES.resolve("duplicate-name.interface.json"));
    DescriptionException refused = assertThrows(DescriptionException.class, () -> Files2.read(bytes));
    assertEquals("duplicate-name", refused.rule().ruleName());
    System.out.println("duplicate-name: " + refused.diagnostic().spell("duplicate-name.interface.json"));
  }

  @Test
  void aTamperedEmbeddedDescriptionIsRefusedWhenTheFileIsFirstUsed() throws Exception {
    String text = generate(Files2.BILLING, "orders", false);
    String tampered = text.replace("\\\"version\\\": \\\"2.0.0\\\"", "\\\"version\\\": \\\"2.0.1\\\"");
    assertFalse(tampered.equals(text));
    // Compiled and not loaded here: loading it is what must fail.
    Javac.Result result = Javac.compileOnly(Files.createTempDirectory(work, "javac"), Map.of("orders/Billing.java", tampered));
    assertTrue(result.success(), result.diagnostics());
    try (URLClassLoader loader = result.loader()) {
      Throwable failure = assertThrows(ExceptionInInitializerError.class, () -> Class.forName("orders.Billing", true, loader)).getCause();
      assertInstanceOf(IllegalStateException.class, failure);
      System.out.println("tampered: " + failure.getMessage());
      assertTrue(failure.getMessage().endsWith("; generate the file again"), failure.getMessage());
    }
  }

  @Test
  void onlyThePlumbingMakesHandles() {
    IllegalCallerException refused = assertThrows(IllegalCallerException.class, caravan.rpc.Caller::handles);
    assertEquals("caravan-rpc: handles are made by generated code only", refused.getMessage());
  }

  @Test
  void theFileImportsNothingAndIsAsciiBelowTheHead() {
    String text = generate(Files2.BILLING, "orders", false);
    assertFalse(text.contains("\nimport "), "an import");
    assertFalse(text.contains("\r"), "a carriage return");
    String body = text.substring(text.indexOf("public interface"));
    assertTrue(body.chars().allMatch(c -> c == '\n' || (c >= 0x20 && c < 0x7f)), "a character outside printable ASCII below the head");
    String types = generate(Files2.FIXTURES.resolve("types.interface.json"), "types", false);
    String typesBody = types.substring(types.indexOf("public interface"));
    assertTrue(typesBody.chars().allMatch(c -> c == '\n' || (c >= 0x20 && c < 0x7f)), "a character outside printable ASCII below the head");
  }
}
