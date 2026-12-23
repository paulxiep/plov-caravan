package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The names rule across a minor version, as an author meets it: version 1.0.0 has a named type
 * {@code ChargeArgs}; 1.1.0 adds the method {@code charge}, whose arguments record would take that
 * name. Under the reserved rule the type is {@code ChargeArgs_} in both versions, so one caller
 * source, unchanged, compiles and runs against each. A type named {@code Chargeargs} differs from
 * {@code ChargeArgs} only by case, which a file system that ignores case cannot hold as two class
 * files: 1.0.0 compiles, and 1.1.0 is refused, writing nothing.
 */
class UpgradePairTest {
  @TempDir
  Path work;

  private static final Path EXPERIMENTS = Files2.FIXTURES.resolve("experiments/later-method");

  /** The caller's source: the same text for both versions. */
  private static final String CALLER = """
      package orders;

      import caravan.rpc.CallContext;

      public final class Existing {
        private Existing() {}

        public static String pay(Billing billing) {
          Billing.ChargeArgs_ order = new Billing.ChargeArgs_("c1");
          billing.pay(CallContext.background(), Billing.PayArgs.of(order)).join();
          return order.toString();
        }
      }
      """;

  /** A provider of each version (a provider implements every method, so it is the part that changes) and a run of the caller against it. */
  private static String serve(boolean later) {
    return """
        package orders;

        import caravan.rpc.Caravan;
        import caravan.rpc.CallContext;
        import java.util.concurrent.CompletableFuture;
        import java.util.concurrent.CompletionStage;

        public final class Serve {
          private Serve() {}

          public static String run() {
            StringBuilder seen = new StringBuilder();
            Caravan rpc = Caravan.inProcess();
            rpc.provide(Billing.WAGON, new Billing.Provider() {
              @Override
              public CompletionStage<Void> pay(CallContext ctx, Billing.PayInput args) {
                seen.append(args.order().customerId());
                return CompletableFuture.completedFuture(null);
              }
        """ + (later ? """

              @Override
              public CompletionStage<Void> charge(CallContext ctx, Billing.ChargeInput args) {
                return CompletableFuture.completedFuture(null);
              }
        """ : "") + """
            });
            return Existing.pay(rpc.client(Billing.WAGON)) + " reached the provider with " + seen;
          }
        }
        """;
  }

  private record Run(int status, String said) {}

  private static Run generate(Path description) {
    ByteArrayOutputStream err = new ByteArrayOutputStream();
    int status = Generate.run(List.of("generate", description.toString()), new PrintStream(err, true, StandardCharsets.UTF_8), FileOps.REAL);
    return new Run(status, err.toString(StandardCharsets.UTF_8));
  }

  @Test
  void oneUnchangedCallerCompilesAndRunsAgainstBothVersions() throws Exception {
    for (String version : List.of("1.0.0", "1.1.0")) {
      Path orders = Files.createDirectories(work.resolve(version + "/orders"));
      Path description = orders.resolve("billing.interface.json");
      Files.copy(EXPERIMENTS.resolve(version + "/billing.interface.json"), description);
      assertEquals(0, generate(description).status(), version);
      Map<String, String> sources = new LinkedHashMap<>();
      sources.put("orders/Billing.java", Files2.text(orders.resolve("Billing.java")));
      sources.put("orders/Existing.java", CALLER);
      sources.put("orders/Serve.java", serve(version.equals("1.1.0")));
      Javac.Result result = Javac.compile(Files.createDirectories(work.resolve(version + "/javac")), sources);
      assertTrue(result.success(), version + ":\n" + result.diagnostics());
      assertEquals("", result.diagnostics(), "warnings");
      try (URLClassLoader loader = result.loader()) {
        Object said = loader.loadClass("orders.Serve").getMethod("run").invoke(null);
        assertEquals("ChargeArgs_[customerId=c1] reached the provider with c1", said, version);
        System.out.println("upgrade pair: " + version + ": " + said);
      }
    }
  }

  @Test
  void aTypeThatDiffersFromAnArgumentsRecordOnlyByCaseIsRefusedAtTheUpgrade() throws Exception {
    Path orders = Files.createDirectories(work.resolve("orders"));
    Path description = orders.resolve("billing.interface.json");
    Files2.write(description, Files2.text(EXPERIMENTS.resolve("1.0.0/billing.interface.json")).replace("ChargeArgs", "Chargeargs"));
    assertEquals(0, generate(description).status());
    String v1 = Files2.text(orders.resolve("Billing.java"));
    assertTrue(v1.contains("  record Chargeargs(java.lang.String customerId) {"), "1.0.0 names the type as it is");
    Javac.Result result = Javac.compile(Files.createDirectories(work.resolve("javac")), Map.of("orders/Billing.java", v1));
    assertTrue(result.success(), result.diagnostics());
    assertEquals("", result.diagnostics(), "warnings");

    // 1.1.0 adds charge: refused, the generated 1.0.0 file kept as it was, nothing new written.
    byte[] kept = Files.readAllBytes(orders.resolve("Billing.java"));
    Files2.write(description, Files2.text(EXPERIMENTS.resolve("1.1.0/billing.interface.json")).replace("ChargeArgs", "Chargeargs"));
    Map<String, String> before = Files2.snapshot(work);
    Run refused = generate(description);
    assertEquals(1, refused.status());
    assertTrue(refused.said().contains("the type Chargeargs") && refused.said().contains("have Java names that differ only by case"), refused.said());
    assertEquals(before, Files2.snapshot(work));
    assertArrayEquals(kept, Files.readAllBytes(orders.resolve("Billing.java")));
    System.out.println("upgrade pair: Chargeargs at 1.1.0: " + refused.said().trim().replace(work.toString(), "<tmp>"));

    // With no earlier file, 1.1.0 is refused with no destination.
    Files.delete(orders.resolve("Billing.java"));
    assertEquals(1, generate(description).status());
    assertFalse(Files.exists(orders.resolve("Billing.java")));
  }
}
