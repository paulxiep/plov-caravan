package orders;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.RpcError;
import caravan.rpc.RpcInterruptedError;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.atomic.AtomicReference;

/** How a local call follows the provider's stage: cancelling, completing by hand, foreign stages, failures. */
public final class Behaviors {
  private Behaviors() {}

  /** A stage that refuses toCompletableFuture(), as CompletionStage's contract allows. */
  static final class Foreign<T> extends CompletableFuture<T> {
    @Override
    public CompletableFuture<T> toCompletableFuture() {
      throw new UnsupportedOperationException("foreign stage");
    }
  }

  static final class Held implements Billing.Provider {
    volatile CompletableFuture<Billing.Receipt> pending;

    @Override
    public CompletionStage<Billing.Receipt> charge(CallContext ctx, Billing.ChargeInput args) {
      switch (args.customerId()) {
        case "hold":
          pending = new CompletableFuture<>();
          return pending;
        case "foreign": {
          Foreign<Billing.Receipt> stage = new Foreign<>();
          stage.complete(new Billing.Receipt(1, null, "foreign", null));
          return stage;
        }
        case "throw":
          throw new IllegalStateException("thrown by the provider");
        case "null":
          return null;
        default:
          return CompletableFuture.failedFuture(new java.io.IOException("a checked failure"));
      }
    }

    @Override
    public CompletionStage<Void> refund(CallContext ctx, Billing.RefundInput args) {
      return CompletableFuture.completedFuture(null);
    }
  }

  private static Billing.ChargeArgs of(String customer) {
    return Billing.ChargeArgs.of(customer, 1);
  }

  public static List<String> run() throws InterruptedException {
    List<String> log = new ArrayList<>();
    CallContext ctx = CallContext.background();
    Caravan rpc = Caravan.inProcess();
    Held held = new Held();
    rpc.provide(Billing.WAGON, held);
    Billing billing = rpc.client(Billing.WAGON);
    Billing.Blocking blocking = rpc.blocking(Billing.WAGON);

    CompletableFuture<Billing.Receipt> cancelled = billing.charge(ctx, of("hold"));
    cancelled.cancel(true);
    log.add("cancel: caller cancelled " + cancelled.isCancelled() + ", provider stage cancelled " + held.pending.isCancelled());

    CompletableFuture<Billing.Receipt> completed = billing.charge(ctx, of("hold"));
    completed.complete(new Billing.Receipt(0, null, "by hand", null));
    log.add("complete by hand: provider stage cancelled " + held.pending.isCancelled() + ", caller has " + completed.join().id());

    CompletableFuture<Billing.Receipt> call = billing.charge(ctx, of("hold"));
    CompletableFuture<String> derived = call.thenApply(Billing.Receipt::id);
    derived.cancel(true);
    CompletableFuture<Billing.Receipt> stage = held.pending;
    log.add("derived cancel: provider stage cancelled " + stage.isCancelled() + ", call done " + call.isDone());
    stage.complete(new Billing.Receipt(2, null, "later", null));
    log.add("derived cancel: call completes with " + call.join().id());

    log.add("foreign stage: " + billing.charge(ctx, of("foreign")).join().id());

    try {
      billing.charge(ctx, of("throw")).join();
    } catch (CompletionException e) {
      log.add("thrown: " + RpcError.unwrap(e));
    }
    try {
      blocking.charge(ctx, of("throw"));
    } catch (IllegalStateException e) {
      log.add("thrown, blocking: " + e.getMessage());
    }
    try {
      blocking.charge(ctx, of("null"));
    } catch (IllegalStateException e) {
      log.add("null stage: " + e.getMessage());
    }
    try {
      blocking.charge(ctx, of("checked"));
    } catch (CompletionException e) {
      log.add("checked, blocking: " + e.getCause());
    }

    held.pending = null;
    AtomicReference<String> outcome = new AtomicReference<>("none");
    Thread waiter = new Thread(() -> {
      try {
        blocking.charge(ctx, of("hold"));
        outcome.set("answered");
      } catch (RpcInterruptedError e) {
        outcome.set("interrupted, interrupt status " + Thread.currentThread().isInterrupted());
      }
    });
    waiter.start();
    while (held.pending == null) {
      Thread.sleep(5);
    }
    waiter.interrupt();
    waiter.join(10_000);
    log.add("blocking interrupted: " + outcome.get() + ", provider stage cancelled " + held.pending.isCancelled());
    return log;
  }

  @SuppressWarnings({"unchecked", "rawtypes"})
  public static String wrongProvider() {
    try {
      Caravan.inProcess().provide((caravan.rpc.Wagon) Billing.WAGON, "not a provider");
      return "accepted";
    } catch (IllegalArgumentException e) {
      return e.getMessage();
    }
  }
}
