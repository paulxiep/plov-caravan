package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.Descriptions;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Defaults that hold {@code null} inside a list or a map: one null element, a null among others,
 * nested, of bytes, of a struct and of an enum, beside an empty list and a null list. A varargs
 * call with one {@code null} argument passes a null array, so each such element is written typed.
 * The file is compiled at {@code --release 17} with every lint warning an error, with a provider
 * that checks what it receives, and called in process with every argument left out (the provider
 * applies the defaults) and with the same values given.
 */
class NullDefaultsTest {
  @TempDir
  Path work;

  static final String DESCRIPTION = """
      {"format":"build.caravanserai.interface","schemaVersion":"0.1.0","version":"1.0.0","name":"Defaults",
       "$defs":{"Row":{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"}},"required":["id"]},
                "Kind":{"type":"string","enum":["a"]}},
       "methods":[
        {"name":"items","params":[{"name":"values","default":[null],"schema":{"type":"array","items":{"type":["string","null"]}}}]},
        {"name":"mapping","params":[{"name":"values","default":{"k":null},"schema":{"type":"object","additionalProperties":{"type":["string","null"]}}}]},
        {"name":"pair","params":[{"name":"values","default":[null,"a"],"schema":{"type":"array","items":{"type":["string","null"]}}}]},
        {"name":"nested","params":[
          {"name":"inner","default":[[null]],"schema":{"type":"array","items":{"type":"array","items":{"type":["string","null"]}}}},
          {"name":"outer","default":[null],"schema":{"type":"array","items":{"type":["array","null"],"items":{"type":"string"}}}},
          {"name":"maps","default":[{"k":null}],"schema":{"type":"array","items":{"type":"object","additionalProperties":{"type":["integer","null"]}}}},
          {"name":"lists","default":{"k":[null]},"schema":{"type":"object","additionalProperties":{"type":"array","items":{"type":["number","null"]}}}}]},
        {"name":"blobs","params":[
          {"name":"values","default":[null],"schema":{"type":"array","items":{"type":["string","null"],"contentEncoding":"base64"}}},
          {"name":"maybe","default":null,"schema":{"type":["string","null"],"contentEncoding":"base64"}},
          {"name":"one","default":["QQ=="],"schema":{"type":"array","items":{"type":"string","contentEncoding":"base64"}}}]},
        {"name":"named","params":[
          {"name":"rows","default":[null],"schema":{"type":"array","items":{"anyOf":[{"$ref":"#/$defs/Row"},{"type":"null"}]}}},
          {"name":"kinds","default":[null],"schema":{"type":"array","items":{"anyOf":[{"$ref":"#/$defs/Kind"},{"type":"null"}]}}},
          {"name":"flags","default":{"k":null},"schema":{"type":"object","additionalProperties":{"type":["boolean","null"]}}}]},
        {"name":"empty","params":[
          {"name":"values","default":[],"schema":{"type":"array","items":{"type":["string","null"]}}},
          {"name":"none","default":null,"schema":{"type":["array","null"],"items":{"type":["string","null"]}}}]}
       ]}
      """;

  /** The provider checks each input; the caller calls each method twice, with every argument left out and with the defaults given. */
  static final String USE = """
      package samples;

      import caravan.rpc.Caravan;
      import caravan.rpc.CallContext;
      import java.util.Arrays;
      import java.util.Collections;
      import java.util.List;
      import java.util.Map;
      import java.util.concurrent.CompletableFuture;
      import java.util.concurrent.CompletionStage;

      public final class Use {
        private Use() {}

        static final List<String> ONE_NULL = Collections.singletonList(null);
        static final Map<String, String> K_NULL = Collections.singletonMap("k", null);
        static final List<String> PAIR = Arrays.asList(null, "a");
        static final List<List<String>> INNER = List.of(ONE_NULL);
        static final List<List<String>> OUTER = Collections.singletonList(null);
        static final List<Map<String, Long>> MAPS = List.of(Collections.singletonMap("k", null));
        static final Map<String, List<Double>> LISTS = Map.of("k", Collections.singletonList(null));
        static final List<byte[]> BLOBS = Collections.singletonList(null);
        static final List<Defaults.Row> ROWS = Collections.singletonList(null);
        static final List<Defaults.Kind> KINDS = Collections.singletonList(null);
        static final Map<String, Boolean> FLAGS = Collections.singletonMap("k", null);

        static CompletionStage<Void> check(boolean ok, Object what) {
          return ok ? CompletableFuture.completedFuture(null) : CompletableFuture.failedFuture(new AssertionError("received " + what));
        }

        static final class Provider implements Defaults.Provider {
          @Override
          public CompletionStage<Void> items(CallContext c, Defaults.ItemsInput a) {
            return check(a.values().equals(ONE_NULL), a);
          }

          @Override
          public CompletionStage<Void> mapping(CallContext c, Defaults.MappingInput a) {
            return check(a.values().equals(K_NULL), a);
          }

          @Override
          public CompletionStage<Void> pair(CallContext c, Defaults.PairInput a) {
            return check(a.values().equals(PAIR), a);
          }

          @Override
          public CompletionStage<Void> nested(CallContext c, Defaults.NestedInput a) {
            return check(a.inner().equals(INNER) && a.outer().equals(OUTER) && a.maps().equals(MAPS) && a.lists().equals(LISTS), a);
          }

          @Override
          public CompletionStage<Void> blobs(CallContext c, Defaults.BlobsInput a) {
            return check(a.values().equals(BLOBS) && a.maybe() == null && a.one().size() == 1 && Arrays.equals(a.one().get(0), new byte[] {'A'}), a);
          }

          @Override
          public CompletionStage<Void> named(CallContext c, Defaults.NamedInput a) {
            return check(a.rows().equals(ROWS) && a.kinds().equals(KINDS) && a.flags().equals(FLAGS), a);
          }

          @Override
          public CompletionStage<Void> empty(CallContext c, Defaults.EmptyInput a) {
            return check(a.values().isEmpty() && a.none() == null, a);
          }
        }

        public static String run() {
          Caravan rpc = Caravan.inProcess();
          rpc.provide(Defaults.WAGON, new Provider());
          Defaults client = rpc.client(Defaults.WAGON);
          CallContext ctx = CallContext.background();
          StringBuilder out = new StringBuilder();
          // Left out: the provider applies each default.
          client.items(ctx, Defaults.ItemsArgs.of()).join();
          client.mapping(ctx, Defaults.MappingArgs.of()).join();
          client.pair(ctx, Defaults.PairArgs.of()).join();
          client.nested(ctx, Defaults.NestedArgs.of()).join();
          client.blobs(ctx, Defaults.BlobsArgs.of()).join();
          client.named(ctx, Defaults.NamedArgs.of()).join();
          client.empty(ctx, Defaults.EmptyArgs.of()).join();
          out.append("omitted: 7 calls; ");
          // Given: the same values, passed by the caller.
          client.items(ctx, Defaults.ItemsArgs.of().withValues(ONE_NULL)).join();
          client.mapping(ctx, Defaults.MappingArgs.of().withValues(K_NULL)).join();
          client.pair(ctx, Defaults.PairArgs.of().withValues(PAIR)).join();
          client.nested(ctx, Defaults.NestedArgs.of().withInner(INNER).withOuter(OUTER).withMaps(MAPS).withLists(LISTS)).join();
          client.blobs(ctx, Defaults.BlobsArgs.of().withValues(BLOBS).withMaybe(null).withOne(List.of(new byte[] {'A'}))).join();
          client.named(ctx, Defaults.NamedArgs.of().withRows(ROWS).withKinds(KINDS).withFlags(FLAGS)).join();
          client.empty(ctx, Defaults.EmptyArgs.of().withValues(List.of()).withNone(null)).join();
          out.append("given: 7 calls");
          return out.toString();
        }
      }
      """;

  @Test
  void aNullElementIsWrittenTypedAndReachesTheProvider() throws Exception {
    byte[] bytes = Descriptions.format(DESCRIPTION.getBytes(StandardCharsets.UTF_8));
    String text = JavaFile.write(Files2.read(bytes), bytes, new JavaFile.Options("samples", false, "defaults.interface.json"));
    // No varargs call is left with one bare null, and each null element is cast to its element type.
    assertTrue(!text.contains(">list(null)") && !text.contains(">list(null,"), "a bare null element");
    assertTrue(text.contains("caravan.rpc.generated.Plumbing.<java.lang.String>list((java.lang.String) null)"), "the one-null list");
    assertTrue(text.contains("caravan.rpc.generated.Plumbing.<byte[]>list((byte[]) null)"), "the one-null list of bytes");
    assertTrue(text.contains("caravan.rpc.generated.Plumbing.<Row>list((Row) null)"), "the one-null list of a struct");
    assertTrue(text.contains("caravan.rpc.generated.Plumbing.<java.util.List<java.lang.String>>list((java.util.List<java.lang.String>) null)"),
        "the list with one null list");
    Map<String, String> sources = new LinkedHashMap<>();
    sources.put("samples/Defaults.java", text);
    sources.put("samples/Use.java", USE);
    Javac.Result result = Javac.compile(Files.createDirectories(work.resolve("javac")), sources);
    assertTrue(result.success(), result.diagnostics());
    assertEquals("", result.diagnostics(), "warnings");
    try (URLClassLoader loader = result.loader()) {
      Object said = loader.loadClass("samples.Use").getMethod("run").invoke(null);
      assertEquals("omitted: 7 calls; given: 7 calls", said);
      System.out.println("null defaults: " + said);
    }
    // The caller binding compiles too.
    String caller = JavaFile.write(Files2.read(bytes), bytes, new JavaFile.Options("callers", true, "defaults.interface.json"));
    Javac.Result callerResult = Javac.compile(Files.createDirectories(work.resolve("caller")), Map.of("callers/Defaults.java", caller));
    assertTrue(callerResult.success(), callerResult.diagnostics());
    assertEquals("", callerResult.diagnostics(), "warnings");
  }
}
