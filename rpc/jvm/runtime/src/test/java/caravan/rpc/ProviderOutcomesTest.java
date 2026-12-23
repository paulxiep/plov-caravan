package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;

/**
 * Every row of the classification of a provider's outcome on the wire (the README's table, and
 * {@code caravan.rpc.internal.dispatch.ProviderOutcomes}), each through a dispatcher serving the
 * reference interface: the complete answer, and how many reports the host received (exactly one
 * for every reported row, none otherwise). A call in the same process receives the provider's own
 * exception.
 */
class ProviderOutcomesTest {
  /** A declared error outside any generated file, as an author may write one. */
  static final class OtherDeclared extends RpcDeclaredError {
    private static final long serialVersionUID = 1L;

    OtherDeclared(String code) {
      super(code, "custom", null);
    }
  }

  /** The reference provider, whose ping and fail_logical give what the current row says. */
  static final class Scripted extends ConformanceProvider {
    volatile Supplier<CompletionStage<?>> next;

    Scripted() {
      super(null);
    }

    @Override
    @SuppressWarnings("unchecked")
    public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
      return (CompletionStage<Void>) next.get();
    }

    @Override
    @SuppressWarnings("unchecked")
    public CompletionStage<String> failLogical(CallContext ctx, Conformance.FailLogicalInput args) {
      return (CompletionStage<String>) next.get();
    }
  }

  private final List<Throwable> reports = new CopyOnWriteArrayList<>();
  private final Scripted provider = new Scripted();
  private final Dispatcher dispatcher = WireVectorsTest.peer(Caravan.inProcess(), provider, reports);

  private String answer(String method, String args) {
    return answer(dispatcher, method, args);
  }

  private static String answer(Dispatcher dispatcher, String method, String args) {
    byte[] body = ("{\"args\":" + args + "}").getBytes(StandardCharsets.UTF_8);
    List<Dispatcher.Header> headers = List.of(new Dispatcher.Header("Content-Type", "application/json"), new Dispatcher.Header("X-Caravan-Rpc-Version", "2"),
        new Dispatcher.Header("X-Caravan-Rpc-Interface", Conformance.WAGON.identity()),
        new Dispatcher.Header("Authorization", "Bearer " + WireVectors.SHARED_TOKEN));
    Dispatcher.Head head = new Dispatcher.Head("POST", "/_caravan/rpc/Conformance/" + method, headers, Dispatcher.Framing.length(body.length));
    Dispatcher.Response response = dispatcher.dispatch(head, limit -> body).join();
    return response.status() + " " + response.text();
  }

  private record Row(String name, String method, Supplier<CompletionStage<?>> gives, String answer, int reports) {}

  private static Supplier<CompletionStage<?>> fails(Throwable thrown) {
    return () -> CompletableFuture.failedFuture(thrown);
  }

  private static Supplier<CompletionStage<?>> throwsNow(RuntimeException thrown) {
    return () -> {
      throw thrown;
    };
  }

  private static String internal(String message) {
    return "500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"" + message + "\"}}";
  }

  private static String logical(String code, String message) {
    return "200 {\"ok\":false,\"error\":{\"code\":\"" + code + "\",\"message\":\"" + message + "\"}}";
  }

  private static final String PING = "{}";
  private static final String FAIL = "{\"code\":\"c\",\"message\":\"m\"}";
  private static final String INVALID = "logical error requires a non-empty string code and a string message";

  @Test
  void everyRowOfTheClassification() {
    RuntimeException anonymous = new RuntimeException("anonymous") {
      private static final long serialVersionUID = 1L;
    };
    CompletableFuture<Object> cancelled = new CompletableFuture<>();
    cancelled.cancel(true);
    List<Row> rows = List.of(
        // A value.
        new Row("a value that fits", "fail_logical", () -> CompletableFuture.completedFuture("fine"), "200 {\"ok\":true,\"result\":\"fine\"}", 0),
        new Row("null for a method that returns nothing", "ping", () -> CompletableFuture.completedFuture(null), "200 {\"ok\":true,\"result\":null}", 0),
        new Row("a value for a method that returns nothing", "ping", () -> CompletableFuture.completedFuture("not a void result"),
            internal("encode result: result: a method that returns nothing has the result null, not a java.lang.String"), 1),
        new Row("null where the result allows none", "fail_logical", () -> CompletableFuture.completedFuture(null),
            internal("encode result: result: null is not allowed here"), 1),
        new Row("a value of another type", "fail_logical", () -> CompletableFuture.completedFuture(42),
            internal("encode result: result: expected a string, got a java.lang.Integer"), 1),
        // A contract breach, cancellation, a JVM error.
        new Row("null instead of a stage", "ping", () -> null, internal("the provider returned null, not a CompletionStage"), 1),
        new Row("a cancelled stage", "ping", () -> cancelled, internal("the provider's stage was cancelled"), 1),
        new Row("an AssertionError in the stage", "ping", fails(new AssertionError("assertion")), internal("the provider failed"), 1),
        new Row("a StackOverflowError thrown at once", "ping", () -> {
          throw new StackOverflowError("deep");
        }, internal("the provider failed"), 1),
        // Logical errors: code, message and text checked first, whatever the class.
        new Row("a generic error with an empty code", "ping", fails(new RpcRemoteError("", "x", null)), internal(INVALID), 1),
        new Row("a foreign declared error with an empty code", "ping", fails(new OtherDeclared("")), internal(INVALID), 1),
        new Row("a generated declared error with half a surrogate pair", "fail_logical",
            fails(new Conformance.CardDeclined("\ud800", new Conformance.CardDeclinedDetails("f", false))), internal("invalid Unicode in error"), 1),
        new Row("a generic error with half a surrogate pair in its code", "ping", fails(new RpcRemoteError("\ud800", "x", null)),
            internal("invalid Unicode in error"), 1),
        new Row("a listed declared error", "fail_logical", fails(new Conformance.CardDeclined("no", new Conformance.CardDeclinedDetails("f", true))),
            "200 {\"ok\":false,\"error\":{\"code\":\"CardDeclined\",\"message\":\"no\",\"details\":{\"field\":\"f\",\"retryable\":true}}}", 0),
        new Row("a generated declared error the method does not list", "ping",
            fails(new Conformance.CardDeclined("no", new Conformance.CardDeclinedDetails("f", true))), logical("CardDeclined", "no"), 1),
        new Row("a valid foreign declared error", "ping", fails(new OtherDeclared("Foreign")), logical("Foreign", "custom"), 1),
        new Row("a generic error without details", "ping", fails(new RpcRemoteError("Odd", "m", null)), logical("Odd", "m"), 0),
        new Row("a generic error with JSON details", "ping",
            fails(new RpcRemoteError("Odd", "m", new JsonValue.ObjectValue(Map.of("a", JsonValue.NumberValue.of(1))))),
            "200 {\"ok\":false,\"error\":{\"code\":\"Odd\",\"message\":\"m\",\"details\":{\"a\":1}}}", 0),
        new Row("a generic error with details of another type", "ping", fails(new RpcRemoteError("Odd", "m", new Object())),
            internal("the details of a generic remote error are a caravan.rpc.json.JsonValue, not a java.lang.Object"), 1),
        // Any other exception.
        new Row("an ordinary exception in the stage", "ping", fails(new IllegalArgumentException("ordinary")), logical("IllegalArgumentException", "ordinary"),
            1),
        new Row("an ordinary exception thrown at once, no message", "ping", throwsNow(new IllegalStateException()), logical("IllegalStateException", ""), 1),
        new Row("an anonymous exception class", "ping", fails(anonymous), logical(anonymous.getClass().getName(), "anonymous"), 1),
        // An SDK failure of a call the provider made: generic, its text kept off the wire.
        new Row("a transport error from a call the provider made", "ping",
            fails(new RpcTransportError("Downstream.op: no answer from http://downstream.test", 0, "", true, true, null)), internal("the provider failed"), 1),
        new Row("a contract error from a call the provider made", "ping", fails(new RpcContractError(404, "no-provider", "Downstream: not served")),
            internal("the provider failed"), 1),
        new Row("an auth error from a call the provider made, thrown at once", "ping", throwsNow(new RpcAuthError(401, "unauthorized", "Downstream: token refused")),
            internal("the provider failed"), 1),
        new Row("an interrupted call the provider made", "ping", fails(new RpcInterruptedError("Downstream.op: interrupted", new InterruptedException(), false)),
            internal("the provider failed"), 1),
        new Row("an ordinary exception with half a surrogate pair", "ping", fails(new IllegalArgumentException("\udc00")),
            internal("invalid Unicode in error"), 1));
    List<String> wrong = new ArrayList<>();
    for (Row row : rows) {
      reports.clear();
      provider.next = row.gives();
      String got = answer(row.method(), row.method().equals("ping") ? PING : FAIL);
      String line = row.name() + ": " + got + " reports=" + reports.size();
      System.out.println("OUTCOME " + line);
      if (!got.equals(row.answer()) || reports.size() != row.reports()) {
        wrong.add(line + " (expected " + row.answer() + " reports=" + row.reports() + ")");
      }
      if (row.answer().startsWith("500") && reports.size() == 1 && !String.valueOf(reports.get(0).getMessage()).startsWith("caravan-rpc: Conformance.")) {
        wrong.add(row.name() + ": the report does not name the method: " + reports.get(0));
      }
    }
    assertEquals(List.of(), wrong);
  }

  @Test
  void aJvmErrorsMessageIsNotSentButIsReported() {
    provider.next = fails(new AssertionError("a secret the caller must not see"));
    String got = answer("ping", PING);
    assertEquals(internal("the provider failed"), got);
    assertEquals(1, reports.size());
    assertTrue(reports.get(0).getCause() instanceof AssertionError, String.valueOf(reports.get(0)));
  }

  @Test
  void aDownstreamCallThatTimedOutIsAGeneric500AndItsDetailStaysInTheReport() throws Exception {
    // Two hops: the provider returns the future of its own remote call, to a peer that never answers.
    try (RawPeer downstream = new RawPeer(RawPeer.stall())) {
      Conformance client = Caravan.create(Map.of()).client(Conformance.WAGON, ClientOptions.defaults().withUrl(downstream.url()).withToken("t"));
      provider.next = () -> client.ping(CallContext.background().withTimeout(java.time.Duration.ofMillis(350)), Conformance.PingArgs.of());
      String got = answer("ping", PING);
      System.out.println("TWO-HOP " + got + " reports=" + reports.size() + " report cause=" + (reports.isEmpty() ? null : reports.get(0).getCause()));
      assertEquals(internal("the provider failed"), got);
      assertEquals(1, reports.size(), reports.toString());
      Throwable cause = reports.get(0).getCause();
      assertTrue(cause instanceof RpcTransportError && ((RpcTransportError) cause).timedOut(), String.valueOf(cause));
      assertTrue(cause.getMessage().contains(downstream.url()), cause.getMessage());
      assertEquals("caravan-rpc: Conformance.ping: the provider failed", reports.get(0).getMessage());
      assertEquals(1, downstream.requestLines.get());
    }
    // The controls: a declared error and an ordinary exception keep their logical answers.
    reports.clear();
    provider.next = fails(new Conformance.CardDeclined("no", new Conformance.CardDeclinedDetails("f", true)));
    assertEquals("200 {\"ok\":false,\"error\":{\"code\":\"CardDeclined\",\"message\":\"no\",\"details\":{\"field\":\"f\",\"retryable\":true}}}",
        answer("fail_logical", FAIL));
    provider.next = fails(new IllegalArgumentException("ordinary"));
    assertEquals(logical("IllegalArgumentException", "ordinary"), answer("ping", PING));
    assertEquals(1, reports.size(), reports.toString());
  }

  /** Reports to a host reporter that throws {@code thrown} on every call, counting the calls. */
  private static final class FailingReporter extends ArrayList<Throwable> {
    private static final long serialVersionUID = 1L;
    final transient java.util.concurrent.atomic.AtomicInteger calls = new java.util.concurrent.atomic.AtomicInteger();
    final transient Supplier<? extends Throwable> thrown;

    FailingReporter(Supplier<? extends Throwable> thrown) {
      this.thrown = thrown;
    }

    @Override
    public boolean add(Throwable report) {
      calls.incrementAndGet();
      Throwable t = thrown.get();
      if (t instanceof Error) {
        throw (Error) t;
      }
      throw (RuntimeException) t;
    }
  }

  @Test
  void aReporterThatThrowsIsCalledOnceAndTheAnswerStands() {
    List<Supplier<? extends Throwable>> reporters = List.of(() -> new AssertionError("report unavailable"), () -> new IllegalStateException("report unavailable"),
        () -> new LinkageError("report unavailable"));
    List<String> wrong = new ArrayList<>();
    for (Supplier<? extends Throwable> thrown : reporters) {
      String kind = thrown.get().getClass().getSimpleName();
      for (Row row : List.of(new Row("an ordinary exception", "ping", fails(new IllegalArgumentException("ordinary")), logical("IllegalArgumentException", "ordinary"), 1),
          new Row("an empty code", "ping", fails(new RpcRemoteError("", "bad", null)), internal(INVALID), 1),
          new Row("a JVM error", "ping", fails(new AssertionError("hidden")), internal("the provider failed"), 1))) {
        FailingReporter reporter = new FailingReporter(thrown);
        Scripted scripted = new Scripted();
        scripted.next = row.gives();
        Dispatcher failing = WireVectorsTest.peer(Caravan.inProcess(), scripted, reporter);
        String got;
        try {
          got = answer(failing, row.method(), PING);
        } catch (RuntimeException | Error e) {
          got = "no answer: " + e;
        }
        String line = "reporter throws " + kind + ", " + row.name() + ": " + got + " calls=" + reporter.calls.get();
        System.out.println("REPORTER " + line);
        if (!got.equals(row.answer()) || reporter.calls.get() != 1) {
          wrong.add(line + " (expected " + row.answer() + " calls=1)");
        }
      }
    }
    assertEquals(List.of(), wrong);
  }

  @Test
  void aCallInTheSameProcessReceivesTheProvidersOwnException() {
    Caravan rpc = Caravan.inProcess();
    Scripted local = new Scripted();
    rpc.provide(Conformance.WAGON, local);
    OtherDeclared empty = new OtherDeclared("");
    local.next = fails(empty);
    Throwable failure = RpcError.unwrap(org.junit.jupiter.api.Assertions.assertThrows(RuntimeException.class,
        () -> rpc.client(Conformance.WAGON).ping(CallContext.background(), Conformance.PingArgs.of()).join()));
    assertSame(empty, failure);
    AssertionError error = new AssertionError("local");
    local.next = fails(error);
    failure = RpcError.unwrap(org.junit.jupiter.api.Assertions.assertThrows(Throwable.class,
        () -> rpc.client(Conformance.WAGON).ping(CallContext.background(), Conformance.PingArgs.of()).join()));
    assertSame(error, failure);
  }

  @Test
  void aHeldReporterDelaysNoAnswer() throws Exception {
    // The dispatcher's own reporting: the answer is given while the reporter is held, and the report
    // arrives once it is let go. Bound: the answer within 1 s of the request (it takes a few ms).
    java.util.concurrent.CountDownLatch release = new java.util.concurrent.CountDownLatch(1);
    List<Throwable> got = new CopyOnWriteArrayList<>();
    java.util.concurrent.CountDownLatch reported = new java.util.concurrent.CountDownLatch(2);
    Caravan runtime = Caravan.inProcess();
    Scripted scripted = new Scripted();
    runtime.provide(Conformance.WAGON, scripted);
    Dispatcher held = new Dispatcher(new Dispatcher.Options(List.of(new Dispatcher.Served(runtime.route(Conformance.WAGON), null)), "bearer",
        WireVectors.SHARED_TOKEN, WireVectors.MAX_BODY_BYTES, () -> true, error -> {
          try {
            release.await();
          } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
          }
          got.add(error);
          reported.countDown();
        }));
    try {
      for (String message : List.of("first", "second")) {
        scripted.next = fails(new IllegalArgumentException(message));
        long start = System.nanoTime();
        String answer = answer(held, "ping", PING);
        long ms = java.util.concurrent.TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
        System.out.println("HELD-REPORTER answer after " + ms + " ms (bound 1000 ms) with the reporter held: " + answer);
        assertEquals(logical("IllegalArgumentException", message), answer);
        assertTrue(ms < 1000, "the answer took " + ms + " ms");
      }
      assertEquals(List.of(), got, "nothing is reported while the reporter is held");
    } finally {
      release.countDown();
    }
    assertTrue(reported.await(5, java.util.concurrent.TimeUnit.SECONDS), "the reports arrive once the reporter is let go");
    assertEquals(List.of("first", "second"), got.stream().map(Throwable::getMessage).collect(java.util.stream.Collectors.toList()), "once each, in order");
  }
}
