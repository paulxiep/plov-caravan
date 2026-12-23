package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.BiFunction;
import org.junit.jupiter.api.Test;

/**
 * The dispatcher directly ({@code wire/wire-v2.md} §4): each of the eight steps, competing faults,
 * a body that fails on access, and no provider invocation for any refusal. That no body is read
 * before step 6 is measured at the lazy body accessor the dispatcher is given; a control that reads
 * early is caught by the same measure.
 */
class DispatcherStepsTest {
  private static final String TOKEN = "steps-token";
  private static final long LIMIT = 64;
  private static final String PING = "/_caravan/rpc/Conformance/ping";

  private final List<Throwable> reports = new CopyOnWriteArrayList<>();
  private final AtomicBoolean ready = new AtomicBoolean(true);

  private Dispatcher dispatcher(ConformanceProvider provider) {
    Caravan runtime = Caravan.inProcess();
    runtime.provide(Conformance.WAGON, provider);
    return new Dispatcher(new Dispatcher.Options(List.of(new Dispatcher.Served(runtime.route(Conformance.WAGON), null)), "bearer", TOKEN, LIMIT, ready::get,
        reports::add, Runnable::run));
  }

  /** The headers of a valid call, then {@code more}. */
  private static List<Dispatcher.Header> valid(Dispatcher.Header... more) {
    List<Dispatcher.Header> headers = new ArrayList<>(List.of(new Dispatcher.Header("Content-Type", "application/json"),
        new Dispatcher.Header("X-Caravan-Rpc-Version", "2"), new Dispatcher.Header("X-Caravan-Rpc-Interface", Conformance.WAGON.identity()),
        new Dispatcher.Header("Authorization", "Bearer " + TOKEN)));
    headers.addAll(List.of(more));
    return headers;
  }

  private static List<Dispatcher.Header> without(String name, List<Dispatcher.Header> headers) {
    List<Dispatcher.Header> out = new ArrayList<>();
    for (Dispatcher.Header header : headers) {
      if (!header.name().equalsIgnoreCase(name)) {
        out.add(header);
      }
    }
    return out;
  }

  private static List<Dispatcher.Header> with(String name, String value, List<Dispatcher.Header> headers) {
    List<Dispatcher.Header> out = without(name, headers);
    out.add(new Dispatcher.Header(name, value));
    return out;
  }

  /** A body that counts how often it is asked for, and whether before the dispatcher's step 6. */
  private static final class Probe implements Dispatcher.Body {
    final byte[] bytes;
    final AtomicInteger reads = new AtomicInteger();
    final long buffered;

    Probe(String text, long buffered) {
      this.bytes = text.getBytes(StandardCharsets.UTF_8);
      this.buffered = buffered;
    }

    @Override
    public byte[] read(long limit) {
      reads.incrementAndGet();
      return bytes.length > limit ? null : bytes;
    }

    @Override
    public long buffered() {
      return buffered;
    }
  }

  private static Dispatcher.Head post(String path, List<Dispatcher.Header> headers, int length) {
    return new Dispatcher.Head("POST", path, headers, Dispatcher.Framing.length(length));
  }

  private static String code(Dispatcher.Response response) {
    JsonValue.ObjectValue answer = (JsonValue.ObjectValue) WireVectors.parse(response.body());
    JsonValue error = answer.members().get("error");
    return error == null ? null : Repository.string((JsonValue.ObjectValue) error, "code");
  }

  /** One request through {@code server}: the refusal before step 6 that reads the body, if any. */
  static String earlyRead(BiFunction<Dispatcher.Head, Dispatcher.Body, Dispatcher.Response> server, Dispatcher.Head head) {
    Probe probe = new Probe("{\"args\":{}}", 0);
    Dispatcher.Response response = server.apply(head, probe);
    boolean early = response.status() != 200 && !List.of("payload-too-large", "bad-request", "bad-argument", "internal").contains(code(response));
    return early && probe.reads.get() > 0 ? response.status() + " " + code(response) + " after " + probe.reads.get() + " read(s) of the body" : null;
  }

  @Test
  void stepsOneToFiveReadNoBodyAndCallNoProvider() {
    ConformanceProvider provider = new ConformanceProvider(null);
    Dispatcher dispatcher = dispatcher(provider);
    String body = "{\"args\":{}}";
    record Case(String name, Dispatcher.Head head, boolean notReady, int status, String code) {}
    List<Case> cases = List.of(
        new Case("1 version missing", post(PING, without("X-Caravan-Rpc-Version", valid()), body.length()), false, 400, "unsupported-version"),
        new Case("1 version 1", post(PING, with("X-Caravan-Rpc-Version", "1", valid()), body.length()), false, 400, "unsupported-version"),
        new Case("2 no credential", post(PING, without("Authorization", valid()), body.length()), false, 401, "unauthenticated"),
        new Case("2 wrong credential", post(PING, with("Authorization", "Bearer nope", valid()), body.length()), false, 401, "unauthenticated"),
        new Case("2 empty bearer", post(PING, with("Authorization", "Bearer ", valid()), body.length()), false, 401, "unauthenticated"),
        new Case("2 lower-case scheme", post(PING, with("Authorization", "bearer " + TOKEN, valid()), body.length()), false, 401, "unauthenticated"),
        new Case("2 credential twice", post(PING, valid(new Dispatcher.Header("Authorization", "Bearer " + TOKEN)), body.length()), false, 401,
            "unauthenticated"),
        new Case("3 not ready", post(PING, valid(), body.length()), true, 503, "unavailable"),
        new Case("4 unknown interface", post("/_caravan/rpc/Other/ping", valid(), body.length()), false, 404, "unknown-interface"),
        new Case("4 three segments", post("/_caravan/rpc/Conformance/ping/x", valid(), body.length()), false, 404, "unknown-interface"),
        new Case("4 not POST", new Dispatcher.Head("GET", PING, valid(), Dispatcher.Framing.NONE), false, 405, "bad-request"),
        new Case("4 unknown method", post("/_caravan/rpc/Conformance/nope", valid(), body.length()), false, 404, "unknown-method"),
        new Case("5 interface missing", post(PING, without("X-Caravan-Rpc-Interface", valid()), body.length()), false, 400, "interface-mismatch"),
        new Case("5 newer minor", post(PING, with("X-Caravan-Rpc-Interface", "Conformance@1.3.0", valid()), body.length()), false, 400, "interface-mismatch"),
        new Case("6 declared length over the limit", post(PING, valid(), (int) LIMIT + 1), false, 413, "payload-too-large"),
        new Case("6 conflicting lengths", new Dispatcher.Head("POST", PING, valid(), Dispatcher.Framing.INVALID), false, 400, "bad-request"),
        new Case("not an rpc path", post("/elsewhere", valid(), body.length()), false, 404, "unknown-interface"));
    List<String> failures = new ArrayList<>();
    for (Case c : cases) {
      ready.set(!c.notReady());
      Probe probe = new Probe(body, 0);
      Dispatcher.Response response = dispatcher.dispatch(c.head(), probe).join();
      if (response.status() != c.status() || !c.code().equals(code(response)) || probe.reads.get() != 0 || response.bodyRead() != 0 || !response.bodyLeftUnread()
          || !response.headers().equals(Dispatcher.ANSWER_HEADERS)) {
        failures.add(c.name() + ": " + response.status() + " " + response.text() + ", reads " + probe.reads.get() + ", left unread " + response.bodyLeftUnread());
      }
    }
    ready.set(true);
    System.out.println("dispatcher: " + (cases.size() - failures.size()) + " of " + cases.size() + " refusals before the body read none of it and ran nothing");
    assertEquals(List.of(), failures);
    assertEquals(0, provider.invocations.get());
    assertEquals(List.of(), reports);
  }

  @Test
  void stepsSixToEight() {
    ConformanceProvider provider = new ConformanceProvider(null);
    Dispatcher dispatcher = dispatcher(provider);
    // Step 6: a body over the limit with no length stated is read to the limit plus one, and refused.
    Probe chunked = new Probe("{\"args\":{\"pad\":\"" + "a".repeat(100) + "\"}}", 0);
    Dispatcher.Response response = dispatcher.dispatch(new Dispatcher.Head("POST", PING, valid(), Dispatcher.Framing.CHUNKED), chunked).join();
    assertEquals(413, response.status());
    assertEquals(1, chunked.reads.get());
    assertEquals(LIMIT + 1, response.bodyRead());
    assertTrue(response.bodyLeftUnread());
    // Step 6: within the limit, the media type is checked after the size, then the envelope.
    Probe typed = new Probe("{\"args\":{}}", 0);
    response = dispatcher.dispatch(post(PING, with("Content-Type", "text/plain", valid()), 11), typed).join();
    assertEquals("400 bad-request", response.status() + " " + code(response));
    assertEquals(11, response.bodyRead());
    assertFalse(response.bodyLeftUnread());
    response = dispatcher.dispatch(post(PING, valid(), 7), new Probe("{\"args\"", 0)).join();
    assertEquals("400 bad-request", response.status() + " " + code(response));
    response = dispatcher.dispatch(post(PING, valid(), 9), new Probe("{\"args\":1", 0)).join();
    assertEquals("400 bad-request", response.status() + " " + code(response));
    // Step 7: the arguments.
    response = dispatcher.dispatch(post(PING, valid(), 20), new Probe("{\"args\":{\"extra\":1}}", 0)).join();
    assertEquals("400 bad-argument", response.status() + " " + code(response));
    String scalars = "/_caravan/rpc/Conformance/echo_scalars";
    response = dispatcher.dispatch(post(scalars, valid(), 50), new Probe("{\"args\":{\"s\":\"a\",\"n\":9007199254740992,\"f\":1,\"flag\":true}}", 0)).join();
    assertEquals("400 bad-argument", response.status() + " " + code(response));
    assertEquals(0, provider.invocations.get());
    // Step 8: the call.
    response = dispatcher.dispatch(post(PING, valid(), 11), new Probe("{\"args\":{}}", 0)).join();
    assertEquals(200, response.status());
    assertEquals("{\"ok\":true,\"result\":null}", response.text());
    assertEquals(1, provider.invocations.get());
    // A request with no body at all is an envelope fault at step 6.
    response = dispatcher.dispatch(new Dispatcher.Head("POST", PING, valid(), Dispatcher.Framing.NONE), new Probe("", 0)).join();
    assertEquals("400 bad-request", response.status() + " " + code(response));
    assertEquals(List.of(), reports);
  }

  @Test
  void competingFaultsAnswerTheEarliestStep() {
    ConformanceProvider provider = new ConformanceProvider(null);
    Dispatcher dispatcher = dispatcher(provider);
    record Case(String name, Dispatcher.Head head, boolean notReady, String expected) {}
    List<Dispatcher.Header> everythingWrong = List.of(new Dispatcher.Header("Content-Type", "text/plain"), new Dispatcher.Header("Authorization", "Bearer x"),
        new Dispatcher.Header("X-Caravan-Rpc-Interface", "Other@9.9.9"));
    List<Case> cases = List.of(
        new Case("version over every later fault", new Dispatcher.Head("GET", "/_caravan/rpc/Other/x", everythingWrong, Dispatcher.Framing.INVALID), true,
            "400 unsupported-version"),
        new Case("credential over readiness and route", post("/_caravan/rpc/Other/x", with("Authorization", "Bearer x", valid()), 1000), true,
            "401 unauthenticated"),
        new Case("readiness over route", post("/_caravan/rpc/Other/x", valid(), 1000), true, "503 unavailable"),
        new Case("unknown interface over method and version", new Dispatcher.Head("GET", "/_caravan/rpc/Other/x",
            with("X-Caravan-Rpc-Interface", "Other@1.0.0", valid()), Dispatcher.Framing.length(1000)), false, "404 unknown-interface"),
        new Case("unknown method over version and size", post("/_caravan/rpc/Conformance/nope", with("X-Caravan-Rpc-Interface", "Conformance@2.0.0", valid()),
            1000), false, "404 unknown-method"),
        new Case("version mismatch over size", post(PING, with("X-Caravan-Rpc-Interface", "Conformance@2.0.0", valid()), 1000), false,
            "400 interface-mismatch"),
        new Case("size over media type", post(PING, with("Content-Type", "text/plain", valid()), 1000), false, "413 payload-too-large"));
    List<String> failures = new ArrayList<>();
    for (Case c : cases) {
      ready.set(!c.notReady());
      Probe probe = new Probe("{\"args\":{}}", 0);
      Dispatcher.Response response = dispatcher.dispatch(c.head(), probe).join();
      String got = response.status() + " " + code(response);
      if (!got.equals(c.expected()) || probe.reads.get() != 0) {
        failures.add(c.name() + ": " + got + ", reads " + probe.reads.get());
      }
    }
    ready.set(true);
    assertEquals(List.of(), failures);
    assertEquals(0, provider.invocations.get());
  }

  @Test
  void aBodyThatFailsOnAccessIsABadRequestAndRunsNothing() {
    ConformanceProvider provider = new ConformanceProvider(null);
    Dispatcher dispatcher = dispatcher(provider);
    Dispatcher.Response response = dispatcher.dispatch(post(PING, valid(), 11), limit -> {
      throw new IOException("connection reset");
    }).join();
    assertEquals("400 bad-request", response.status() + " " + code(response));
    assertTrue(response.text().contains("failed to read request body"), response.text());
    assertTrue(response.bodyLeftUnread());
    assertEquals(0, provider.invocations.get());
  }

  @Test
  void theEarlyReadMeasureCatchesAServerThatReadsFirst() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null));
    Dispatcher.Head refused = post(PING, with("Authorization", "Bearer wrong", valid()), 11);
    assertNull(earlyRead((head, body) -> dispatcher.dispatch(head, body).join(), refused));
    // The control: a server that buffers the body before dispatching must fail the same measure.
    BiFunction<Dispatcher.Head, Dispatcher.Body, Dispatcher.Response> readsFirst = (head, body) -> {
      byte[] taken;
      try {
        taken = body.read(LIMIT);
      } catch (Exception e) {
        throw new IllegalStateException(e);
      }
      return dispatcher.dispatch(head, limit -> taken).join();
    };
    String caught = earlyRead(readsFirst, refused);
    assertNotNull(caught, "the control that reads early was not caught");
    System.out.println("dispatcher: the early-read control was caught: " + caught);
  }

  @Test
  void bytesTheHttpLayerBufferedAreReportedApart() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null));
    Dispatcher.Response refused = dispatcher.dispatch(post(PING, with("Authorization", "Bearer wrong", valid()), 11), new Probe("{\"args\":{}}", 4096)).join();
    assertEquals(401, refused.status());
    assertEquals(0, refused.bodyRead());
    assertEquals(4096, refused.bodyBuffered());
    Dispatcher.Response served = dispatcher.dispatch(post(PING, valid(), 11), new Probe("{\"args\":{}}", 11)).join();
    assertEquals(11, served.bodyRead());
    assertEquals(11, served.bodyBuffered());
  }

  @Test
  void every401IsTheSameAnswer() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null));
    Dispatcher none = new Dispatcher(new Dispatcher.Options(List.of(), "bearer", null, LIMIT, () -> true, reports::add, Runnable::run));
    List<Dispatcher.Response> answers = List.of(
        dispatcher.dispatch(post(PING, with("Authorization", "Bearer wrong", valid()), 11), new Probe("", 0)).join(),
        dispatcher.dispatch(post("/_caravan/rpc/Other/ping", without("Authorization", valid()), 11), new Probe("", 0)).join(),
        none.dispatch(post(PING, valid(), 11), new Probe("", 0)).join());
    for (Dispatcher.Response answer : answers) {
      assertEquals(401, answer.status());
      assertArrayEquals(answers.get(0).body(), answer.body());
      assertEquals(answers.get(0).headers(), answer.headers());
    }
  }

  @Test
  void healthAnswersReadinessAndNamesNothing() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null));
    Dispatcher.Head health = new Dispatcher.Head("GET", "/_caravan/health", List.of(), Dispatcher.Framing.NONE);
    assertEquals("200 {\"ok\":true}", status(dispatcher.dispatch(health, new Probe("", 0)).join()));
    ready.set(false);
    assertEquals("503 {\"ok\":false,\"error\":{\"code\":\"unavailable\",\"message\":\"server is unavailable\"}}", status(dispatcher.dispatch(health,
        new Probe("", 0)).join()));
    ready.set(true);
    assertEquals(405, dispatcher.dispatch(new Dispatcher.Head("POST", "/_caravan/health", List.of(), Dispatcher.Framing.NONE), new Probe("", 0)).join().status());
  }

  private static String status(Dispatcher.Response response) {
    return response.status() + " " + response.text();
  }

  /** A stage that refuses {@code toCompletableFuture()}, as that method's contract allows. */
  static final class ForeignStage<T> extends CompletableFuture<T> {
    @Override
    public CompletableFuture<T> toCompletableFuture() {
      throw new UnsupportedOperationException("foreign stage");
    }

    @Override
    public <U> CompletableFuture<U> newIncompleteFuture() {
      return new CompletableFuture<>();
    }
  }

  @Test
  void aForeignStageIsFollowedAndNeverAskedForAFuture() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null) {
      @Override
      public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
        ForeignStage<String> stage = new ForeignStage<>();
        new Thread(() -> stage.complete(args.text().toUpperCase(java.util.Locale.ROOT))).start();
        return stage;
      }
    });
    Dispatcher.Response response = dispatcher.dispatch(post("/_caravan/rpc/Conformance/async_echo", valid(), 21), new Probe("{\"args\":{\"text\":\"hi\"}}", 0))
        .join();
    assertEquals("200 {\"ok\":true,\"result\":\"HI\"}", status(response));
    assertEquals(List.of(), reports);
  }

  @Test
  void whatAProviderThrowsIsAnsweredByItsKind() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null) {
      @Override
      public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
        // A declared error the method does not list.
        throw new Conformance.CardDeclined("not listed", new Conformance.CardDeclinedDetails("amount", true));
      }

      @Override
      public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
        throw new IllegalStateException("boom");
      }

      @Override
      public CompletionStage<Conformance.EchoScalars> echoScalars(CallContext ctx, Conformance.EchoScalarsInput args) {
        // A result the description cannot carry.
        return CompletableFuture.completedFuture(new Conformance.EchoScalars(Double.NaN, true, null, 1, "s"));
      }

      @Override
      public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
        return CompletableFuture.failedFuture(new RpcRemoteError("Odd", "details of no JSON type", new Object()));
      }
    });
    assertEquals("200 {\"ok\":false,\"error\":{\"code\":\"CardDeclined\",\"message\":\"not listed\"}}",
        status(dispatcher.dispatch(post(PING, valid(), 11), new Probe("{\"args\":{}}", 0)).join()));
    assertEquals("200 {\"ok\":false,\"error\":{\"code\":\"IllegalStateException\",\"message\":\"boom\"}}",
        status(dispatcher.dispatch(post("/_caravan/rpc/Conformance/echo_bytes", valid(), 20), new Probe("{\"args\":{\"data\":\"\"}}", 0)).join()));
    Dispatcher.Response unencodable = dispatcher.dispatch(post("/_caravan/rpc/Conformance/echo_scalars", valid(), 50),
        new Probe("{\"args\":{\"s\":\"a\",\"n\":1,\"f\":1,\"flag\":true,\"maybe\":null}}", 0)).join();
    assertEquals(500, unencodable.status());
    assertEquals("internal", code(unencodable));
    assertTrue(unencodable.text().startsWith("{\"ok\":false,\"error\":{\"code\":\"internal\","), unencodable.text());
    Dispatcher.Response odd = dispatcher.dispatch(post("/_caravan/rpc/Conformance/async_echo", valid(), 21), new Probe("{\"args\":{\"text\":\"hi\"}}", 0))
        .join();
    assertEquals("500 internal", odd.status() + " " + code(odd));
    // Each is reported: the unlisted declared error, the undeclared one, and the two broken answers.
    assertEquals(4, reports.size(), reports.toString());
  }

  @Test
  void aProviderThatBreaksItsContractIsAnswered500InternalAndReported() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null) {
      @Override
      public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
        return null;
      }

      @Override
      public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
        // A stage that refuses the completion callback.
        return new CompletableFuture<byte[]>() {
          @Override
          public CompletableFuture<byte[]> whenComplete(java.util.function.BiConsumer<? super byte[], ? super Throwable> action) {
            throw new UnsupportedOperationException("no callbacks");
          }
        };
      }

      @Override
      @SuppressWarnings("unchecked")
      public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
        // A result of another type, past an unchecked cast.
        return (CompletionStage<String>) (CompletionStage<?>) CompletableFuture.completedFuture(42);
      }
    });
    assertEquals("500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"the provider returned null, not a CompletionStage\"}}",
        status(dispatcher.dispatch(post(PING, valid(), 11), new Probe("{\"args\":{}}", 0)).join()));
    assertEquals("500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"the provider's stage refused a completion callback\"}}",
        status(dispatcher.dispatch(post("/_caravan/rpc/Conformance/echo_bytes", valid(), 20), new Probe("{\"args\":{\"data\":\"\"}}", 0)).join()));
    Dispatcher.Response wrongType = dispatcher.dispatch(post("/_caravan/rpc/Conformance/async_echo", valid(), 21), new Probe("{\"args\":{\"text\":\"hi\"}}", 0))
        .join();
    assertEquals("500 internal", wrongType.status() + " " + code(wrongType));
    assertTrue(wrongType.text().contains("\"message\":\"encode result: "), wrongType.text());
    // Each is reported, naming the method.
    assertEquals(3, reports.size(), reports.toString());
    assertTrue(reports.get(0).getMessage().equals("caravan-rpc: Conformance.ping: the provider returned null, not a CompletionStage"), reports.toString());
  }

  @Test
  void theProviderReceivesTheRequestsTraceContext() {
    Dispatcher dispatcher = dispatcher(new ConformanceProvider(null));
    String traceparent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01";
    Dispatcher.Response response = dispatcher.dispatch(post("/_caravan/rpc/Conformance/echo_trace",
        valid(new Dispatcher.Header("traceparent", traceparent), new Dispatcher.Header("tracestate", "k=v")), 11), new Probe("{\"args\":{}}", 0)).join();
    assertEquals("200 {\"ok\":true,\"result\":{\"forwarded\":null,\"traceparent\":\"" + traceparent + "\",\"tracestate\":\"k=v\"}}", status(response));
  }

  @Test
  void aReporterThatIsStuckDelaysNoAnswerAndIsToldWhatItLost() throws Exception {
    CountDownLatch reached = new CountDownLatch(1);
    CountDownLatch held = new CountDownLatch(1);
    CountDownLatch told = new CountDownLatch(1);
    Caravan runtime = Caravan.inProcess();
    runtime.provide(Conformance.WAGON, new ConformanceProvider(null) {
      @Override
      public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
        return CompletableFuture.failedFuture(new IllegalStateException("undeclared"));
      }
    });
    Dispatcher dispatcher = new Dispatcher(
        new Dispatcher.Options(List.of(new Dispatcher.Served(runtime.route(Conformance.WAGON), null)), "bearer", TOKEN, LIMIT, () -> true, error -> {
          reports.add(error);
          reached.countDown();
          try {
            assertTrue(held.await(30, TimeUnit.SECONDS));
          } catch (InterruptedException e) {
            throw new AssertionError(e);
          }
          if (String.valueOf(error.getMessage()).contains("were lost")) {
            told.countDown();
          }
        }));
    String body = "{\"args\":{}}";
    try {
      assertEquals(200, dispatcher.dispatch(post(PING, valid(), body.length()), new Probe(body, 0)).join().status());
      assertTrue(reached.await(30, TimeUnit.SECONDS));
      for (int i = 0; i < 1000; i++) {
        assertEquals(200, dispatcher.dispatch(post(PING, valid(), body.length()), new Probe(body, 0)).join().status());
      }
      assertEquals(1, reports.size(), "answered with the reporter still at the first report");
    } finally {
      held.countDown();
    }
    assertTrue(told.await(30, TimeUnit.SECONDS), "never told of a loss; reports " + reports.size());
    assertEquals(1 + 256 + 1, reports.size());
    assertEquals("caravan-rpc: 744 reports were lost: the reporter took them too slowly", reports.get(257).getMessage());
  }
}
