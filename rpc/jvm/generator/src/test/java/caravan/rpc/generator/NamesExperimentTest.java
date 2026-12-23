package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.Description;
import caravan.rpc.description.ReadDescription;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * An experiment on nested names, with real generated Java, under the generator's rule
 * (reserved names) and the rule compared with it (claim order): version 1.0.0 is generated and an
 * author's sources are written against it; version 1.1.0 adds a method (allowed in a minor version,
 * {@code wire/interface.md} §9); the file is generated again and the same sources compiled. Wire
 * compatibility (what the description change does on the wire) and source compatibility (which
 * sources still compile, and whether a name now denotes another type) are recorded apart. The
 * generated files and the sources are kept under {@code target/names-experiment} for the Scala half
 * of the experiment, run outside Maven.
 */
class NamesExperimentTest {
  @TempDir
  Path work;

  private static final Path KEPT = Path.of("target/names-experiment");

  private static final String LATER_METHOD_CALLER = """
      package experiment;

      import caravan.rpc.CallContext;
      import java.util.concurrent.CompletableFuture;

      public final class PayCaller {
        private PayCaller() {}

        public static CompletableFuture<Void> pay(Billing billing) {
          Billing.@TYPE@ order = new Billing.@TYPE@("c1");
          return billing.pay(CallContext.background(), Billing.PayArgs.of(order));
        }
      }
      """;

  private static final String LATER_METHOD_PROVIDER = """
      package experiment;

      import caravan.rpc.CallContext;
      import java.util.concurrent.CompletableFuture;
      import java.util.concurrent.CompletionStage;

      public final class PayProvider implements Billing.Provider {
        @Override
        public CompletionStage<Void> pay(CallContext ctx, Billing.PayInput args) {
          Billing.@TYPE@ order = args.order();
          return order.customerId().isEmpty() ? CompletableFuture.failedFuture(new IllegalArgumentException("empty")) : CompletableFuture.completedFuture(null);
        }
      }
      """;

  private static final String LATER_METHOD_SAMPLE = """
      package experiment;

      public final class Sample {
        private Sample() {}

        public static Object sample() {
          return new Billing.@TYPE@("c1");
        }
      }
      """;

  private static final String LATER_TYPE_CALLER = """
      package experiment;

      import caravan.rpc.CallContext;
      import java.util.concurrent.CompletableFuture;

      public final class ChargeCaller {
        private ChargeCaller() {}

        public static CompletableFuture<Void> charge(Billing billing) {
          return billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1"));
        }
      }
      """;

  private static final String LATER_TYPE_PROVIDER = """
      package experiment;

      import caravan.rpc.CallContext;
      import java.util.concurrent.CompletableFuture;
      import java.util.concurrent.CompletionStage;

      public final class ChargeProvider implements Billing.Provider {
        @Override
        public CompletionStage<Void> charge(CallContext ctx, Billing.ChargeInput args) {
          return args.customerId().isEmpty() ? CompletableFuture.failedFuture(new IllegalArgumentException("empty")) : CompletableFuture.completedFuture(null);
        }
      }
      """;

  /** What one rule gave in one experiment. */
  record Outcome(boolean wireCompatible, List<String> changedMeaning, Map<String, String> compiles) {}

  private static ReadDescription read(String experiment, String version) {
    return Files2.read(Files2.bytes(Files2.FIXTURES.resolve("experiments/" + experiment + "/" + version + "/billing.interface.json")));
  }

  /** Whether {@code later} only adds to {@code earlier} what a minor version may add: every method, error and type kept as it was. */
  private static boolean minorAddition(Description earlier, Description later) {
    String[] a = earlier.version().split("\\.");
    String[] b = later.version().split("\\.");
    boolean versions = a[0].equals(b[0]) && Long.parseLong(b[1]) > Long.parseLong(a[1]);
    boolean kept = later.methods().containsAll(earlier.methods());
    for (Map.Entry<String, caravan.rpc.description.DeclaredError> e : earlier.errors().entrySet()) {
      kept &= e.getValue().equals(later.errors().get(e.getKey()));
    }
    for (Map.Entry<String, caravan.rpc.description.NamedType> e : earlier.types().entrySet()) {
      kept &= e.getValue().equals(later.types().get(e.getKey()));
    }
    return earlier.name().equals(later.name()) && versions && kept;
  }

  /** The Java names whose meaning changed: a name both versions hold, for different things. */
  private static List<String> changedMeaning(NestedNames.Assigned before, NestedNames.Assigned after) {
    Map<String, String> was = new HashMap<>();
    before.all().forEach((entity, name) -> was.put(name, entity));
    List<String> out = new ArrayList<>();
    after.all().forEach((entity, name) -> {
      String earlier = was.get(name);
      if (earlier != null && !earlier.equals(entity)) {
        out.add(name + " was " + earlier + ", is " + entity);
      }
    });
    return out;
  }

  private Outcome experiment(String experiment, String ruleName, NestedNames rule, Map<String, String> authors) throws IOException {
    ReadDescription v1 = read(experiment, "1.0.0");
    ReadDescription v11 = read(experiment, "1.1.0");
    Map<String, String> files = new LinkedHashMap<>();
    for (ReadDescription d : List.of(v1, v11)) {
      byte[] bytes = Files2.bytes(Files2.FIXTURES.resolve("experiments/" + experiment + "/" + d.description().version() + "/billing.interface.json"));
      String text = JavaFile.write(d, bytes, new JavaFile.Options("experiment", false, "billing.interface.json"), rule);
      files.put(d.description().version(), text);
      Files2.write(KEPT.resolve(ruleName + "/" + experiment + "/" + d.description().version() + "/experiment/Billing.java"), text);
    }
    authors.forEach((name, text) -> Files2.write(KEPT.resolve(ruleName + "/" + experiment + "/authors/experiment/" + name + ".java"), text));
    Map<String, String> compiles = new LinkedHashMap<>();
    for (Map.Entry<String, String> author : authors.entrySet()) {
      for (String version : List.of("1.0.0", "1.1.0")) {
        Map<String, String> sources = Map.of("experiment/Billing.java", files.get(version), "experiment/" + author.getKey() + ".java", author.getValue());
        Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), sources);
        String error = result.diagnostics().lines().filter(l -> l.startsWith("ERROR")).findFirst().orElse("");
        compiles.put(author.getKey() + " " + version, result.success() ? "compiles" : "fails: " + error);
      }
    }
    Outcome outcome = new Outcome(minorAddition(v1.description(), v11.description()),
        changedMeaning(rule.assign(v1.description()), rule.assign(v11.description())), compiles);
    System.out.println("experiment " + experiment + ", " + ruleName + ": wire: 1.1.0 is " + (outcome.wireCompatible() ? "" : "not ")
        + "a minor addition to 1.0.0; names that now denote another type: " + outcome.changedMeaning());
    outcome.compiles().forEach((what, how) -> System.out.println("experiment " + experiment + ", " + ruleName + ": " + what + " " + how));
    return outcome;
  }

  private static Map<String, String> laterMethodAuthors(String type) {
    Map<String, String> out = new LinkedHashMap<>();
    out.put("PayCaller", LATER_METHOD_CALLER.replace("@TYPE@", type));
    out.put("PayProvider", LATER_METHOD_PROVIDER.replace("@TYPE@", type));
    out.put("Sample", LATER_METHOD_SAMPLE.replace("@TYPE@", type));
    return out;
  }

  private static Map<String, String> laterTypeAuthors() {
    Map<String, String> out = new LinkedHashMap<>();
    out.put("ChargeCaller", LATER_TYPE_CALLER);
    out.put("ChargeProvider", LATER_TYPE_PROVIDER);
    return out;
  }

  @Test
  void aLaterMethodClaimingTheNameOfAnExistingType() throws IOException {
    // Against 1.0.0, the named type ChargeArgs is ChargeArgs_ under the reserved rule and ChargeArgs under claim order.
    Outcome reserved = experiment("later-method", "reserved", NestedNames.RESERVED, laterMethodAuthors("ChargeArgs_"));
    Outcome claimed = experiment("later-method", "claim-order", ClaimOrderNames.RULE, laterMethodAuthors("ChargeArgs"));
    assertTrue(reserved.wireCompatible() && claimed.wireCompatible());
    for (Outcome o : List.of(reserved, claimed)) {
      for (String author : List.of("PayCaller", "PayProvider", "Sample")) {
        assertEquals("compiles", o.compiles().get(author + " 1.0.0"), author);
      }
      // Any provider of 1.0.0 lacks the method 1.1.0 adds, whatever the names.
      assertTrue(o.compiles().get("PayProvider 1.1.0").contains("does not override abstract method charge"), o.compiles().toString());
    }
    assertEquals(List.of(), reserved.changedMeaning());
    assertEquals("compiles", reserved.compiles().get("PayCaller 1.1.0"));
    assertEquals("compiles", reserved.compiles().get("Sample 1.1.0"));
    assertEquals(List.of("ChargeArgs was ChargeArgs, is helper charge args"), claimed.changedMeaning());
    assertTrue(claimed.compiles().get("PayCaller 1.1.0").startsWith("fails: "), claimed.compiles().toString());
    // The silent case: it compiles, and the name now denotes the new method's arguments.
    assertEquals("compiles", claimed.compiles().get("Sample 1.1.0"));
  }

  @Test
  void aLaterMethodBringingATypeNamedLikeAnExistingHelper() throws IOException {
    Outcome reserved = experiment("later-type", "reserved", NestedNames.RESERVED, laterTypeAuthors());
    Outcome claimed = experiment("later-type", "claim-order", ClaimOrderNames.RULE, laterTypeAuthors());
    for (Outcome o : List.of(reserved, claimed)) {
      assertTrue(o.wireCompatible());
      assertEquals(List.of(), o.changedMeaning());
      assertEquals("compiles", o.compiles().get("ChargeCaller 1.0.0"));
      assertEquals("compiles", o.compiles().get("ChargeCaller 1.1.0"));
      assertEquals("compiles", o.compiles().get("ChargeProvider 1.0.0"));
      assertTrue(o.compiles().get("ChargeProvider 1.1.0").contains("does not override abstract method audit"), o.compiles().toString());
    }
  }
}
