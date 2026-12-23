package names;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;

/** An author's provider and caller of the names fixture: every escaped name, written as the guide says. */
public final class UseNames implements Billing.Provider {
  @Override
  public CompletionStage<Billing.Record> charge(CallContext ctx, Billing.ChargeInput a) {
    long sum = a.class_() + a.toString_() + a.hashCode_() + a.getClass_() + a.notifyAll_() + a.clone_() + a.finalize_() + a.wait_() + a.notify_();
    return CompletableFuture.completedFuture(new Billing.Record(a.caravan_(), sum, null, a.of_() + a.withX() + a.x(), a.java_(), a.yield()));
  }

  @Override
  public CompletionStage<Billing.ChargeArgs_> class_(CallContext ctx, Billing.ClassInput a) {
    return CompletableFuture.completedFuture(new Billing.ChargeArgs_(a.p().x()));
  }

  @Override
  public CompletionStage<Billing.String> default_(CallContext ctx, Billing.DefaultInput a) {
    return CompletableFuture.completedFuture(new Billing.String(a.e().wire()));
  }

  @Override
  public CompletionStage<Void> getClass(CallContext ctx, Billing.GetClassInput a) {
    return CompletableFuture.completedFuture(null);
  }

  @Override
  public CompletionStage<Void> goto_(CallContext ctx, Billing.GotoInput a) {
    return CompletableFuture.failedFuture(new Billing.Blocking_("blocked", new Billing.Provider_(7)));
  }

  @Override
  public CompletionStage<Billing.WAGON_> new_(CallContext ctx, Billing.NewInput a) {
    return CompletableFuture.completedFuture(new Billing.WAGON_(a.b().x()));
  }

  @Override
  public CompletionStage<Void> null_(CallContext ctx, Billing.NullInput a) {
    return CompletableFuture.completedFuture(null);
  }

  @Override
  public CompletionStage<Void> record(CallContext ctx, Billing.RecordInput a) {
    return CompletableFuture.failedFuture(new Billing.ChargeInput_());
  }

  @Override
  public CompletionStage<Void> toString(CallContext ctx, Billing.ToStringInput a) {
    return CompletableFuture.completedFuture(null);
  }

  @Override
  public CompletionStage<Void> true_(CallContext ctx, Billing.TrueInput a) {
    return a.o().value() == 5 ? CompletableFuture.completedFuture(null) : CompletableFuture.failedFuture(new IllegalStateException("default"));
  }

  @Override
  public CompletionStage<Void> var(CallContext ctx, Billing.VarInput a) {
    return CompletableFuture.completedFuture(null);
  }

  @Override
  public CompletionStage<Void> wait(CallContext ctx, Billing.WaitInput a) {
    return CompletableFuture.completedFuture(null);
  }

  @Override
  public CompletionStage<Void> yield(CallContext ctx, Billing.YieldInput a) {
    return CompletableFuture.completedFuture(null);
  }

  public static List<String> run() {
    List<String> log = new ArrayList<>();
    CallContext ctx = CallContext.background();
    Caravan rpc = Caravan.inProcess();
    rpc.provide(Billing.WAGON, new UseNames());
    Billing.Blocking b = rpc.blocking(Billing.WAGON);
    Billing.Record r = b.charge(ctx, Billing.ChargeArgs.of(1, 2, 3, 4, 5, 6, 7, 8, 9, true).withOf_(10).withWithX(20).withX(30).withJava_("jj"));
    log.add("charge: " + r);
    log.add("defaults: " + b.charge(ctx, Billing.ChargeArgs.of(0, 0, 0, 0, 0, 0, 0, 0, 0, false)));
    log.add("class: " + b.class_(ctx, Billing.ClassArgs.of(new Billing.Provider_(3))));
    log.add("default: " + b.default_(ctx, Billing.DefaultArgs.of(Billing.EnumDesc_._x000041__x000042)) + " "
        + Billing.EnumDesc_.A_x00002dB.wire() + " " + Billing.EnumDesc_.A_B.wire());
    log.add("new: " + b.new_(ctx, Billing.NewArgs.of(new Billing.Billing__(4))));
    try {
      b.goto_(ctx, Billing.GotoArgs.of());
    } catch (Billing.Blocking_ e) {
      log.add("goto: " + e.code() + " " + e.details().x());
    }
    try {
      b.record(ctx, Billing.RecordArgs.of());
    } catch (Billing.ChargeInput_ e) {
      log.add("record: " + e.code());
    }
    b.true_(ctx, Billing.TrueArgs.of());
    b.null_(ctx, Billing.NullArgs.of(Billing.Object.X));
    b.getClass(ctx, Billing.GetClassArgs.of());
    b.toString(ctx, Billing.ToStringArgs.of());
    b.wait(ctx, Billing.WaitArgs.of());
    b.var(ctx, Billing.VarArgs.of());
    b.yield(ctx, Billing.YieldArgs.of());
    log.add("all methods called");
    return log;
  }
}
