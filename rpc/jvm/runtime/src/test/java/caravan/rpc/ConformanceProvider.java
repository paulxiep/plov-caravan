package caravan.rpc;

import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.Executor;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * The reference interface's provider, as the shared vectors expect it ({@code wire/wire-v2.md} §6,
 * and the reference peer of {@code conformance/peer}): each method echoes what it is given, {@code
 * fail_logical} answers the error it names, and {@code echo_trace} reports the trace context it
 * received and, when asked, forwards the call to {@code downstream} on another executor with that
 * context. It counts its invocations.
 */
class ConformanceProvider implements Conformance.Provider {
  private static final Executor HOP = Executors.newCachedThreadPool(runnable -> {
    Thread thread = new Thread(runnable, "second-hop");
    thread.setDaemon(true);
    return thread;
  });

  final AtomicInteger invocations = new AtomicInteger();
  private final Conformance downstream;

  ConformanceProvider(Conformance downstream) {
    this.downstream = downstream;
  }

  @Override
  public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
    invocations.incrementAndGet();
    if (args.delayMs() <= 0) {
      return CompletableFuture.completedFuture(args.text());
    }
    return CompletableFuture.supplyAsync(args::text, CompletableFuture.delayedExecutor(args.delayMs(), TimeUnit.MILLISECONDS));
  }

  @Override
  public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
    invocations.incrementAndGet();
    return CompletableFuture.completedFuture(args.data());
  }

  @Override
  public CompletionStage<Conformance.EchoCollections> echoCollections(CallContext ctx, Conformance.EchoCollectionsInput args) {
    invocations.incrementAndGet();
    return CompletableFuture.completedFuture(new Conformance.EchoCollections(args.counts(), args.items(), args.mode(), args.record()));
  }

  @Override
  public CompletionStage<Conformance.EchoOptional> echoOptional(CallContext ctx, Conformance.EchoOptionalInput args) {
    invocations.incrementAndGet();
    return CompletableFuture.completedFuture(new Conformance.EchoOptional(args.count(), args.label(), args.req(), args.tag()));
  }

  @Override
  public CompletionStage<Conformance.EchoScalars> echoScalars(CallContext ctx, Conformance.EchoScalarsInput args) {
    invocations.incrementAndGet();
    return CompletableFuture.completedFuture(new Conformance.EchoScalars(args.f(), args.flag(), args.maybe(), args.n(), args.s()));
  }

  @Override
  public CompletionStage<Conformance.TraceReport> echoTrace(CallContext ctx, Conformance.EchoTraceInput args) {
    invocations.incrementAndGet();
    if (!args.forward()) {
      return CompletableFuture.completedFuture(new Conformance.TraceReport(null, ctx.traceparent(), ctx.tracestate()));
    }
    if (downstream == null) {
      return CompletableFuture.failedFuture(new IllegalStateException("downstream peer not configured"));
    }
    // The context crosses an executor as an argument: nothing is bound to a thread.
    return CompletableFuture.supplyAsync(() -> ctx, HOP)
        .thenCompose(hop -> downstream.echoTrace(hop, Conformance.EchoTraceArgs.of().withForward(false).withText(args.text())))
        .thenApply(sub -> new Conformance.TraceReport(new Conformance.ForwardedTrace(args.text(), sub.traceparent(), sub.tracestate()), ctx.traceparent(),
            ctx.tracestate()));
  }

  @Override
  public CompletionStage<String> failLogical(CallContext ctx, Conformance.FailLogicalInput args) {
    invocations.incrementAndGet();
    if (args.code().equals(Conformance.CardDeclined.CODE) && args.withDetails()) {
      return CompletableFuture.failedFuture(new Conformance.CardDeclined(args.message(), new Conformance.CardDeclinedDetails("amount", false)));
    }
    if (args.code().equals(Conformance.LimitExceeded.CODE) && !args.withDetails()) {
      throw new Conformance.LimitExceeded(args.message());
    }
    JsonValue details = args.withDetails() ? new JsonValue.ObjectValue(Map.of("field", new JsonValue.StringValue("amount"), "retryable", JsonValue.BooleanValue.FALSE)) : null;
    return CompletableFuture.failedFuture(new RpcRemoteError(args.code(), args.message(), details));
  }

  @Override
  public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
    invocations.incrementAndGet();
    return CompletableFuture.completedFuture(null);
  }
}
