package names

import caravan.rpc.{CallContext, Caravan}
import java.util.concurrent.{CompletableFuture, CompletionStage}

/** A Scala provider and caller of the names fixture: every escaped name; Scala's own keywords in backquotes. */
final class UseNames extends Billing.Provider:
  private def done(): CompletionStage[Void] = CompletableFuture.completedFuture(null)

  override def charge(ctx: CallContext, a: Billing.ChargeInput): CompletionStage[Billing.Record] =
    val sum = a.class_() + a.toString_() + a.hashCode_() + a.getClass_() + a.notifyAll_() + a.clone_() + a.finalize_() + a.wait_() + a.notify_()
    CompletableFuture.completedFuture(new Billing.Record(a.caravan_(), sum.toDouble, null, a.of_() + a.withX() + a.x(), a.java_(), a.`yield`()))
  override def class_(ctx: CallContext, a: Billing.ClassInput): CompletionStage[Billing.ChargeArgs_] =
    CompletableFuture.completedFuture(new Billing.ChargeArgs_(a.p().x()))
  override def default_(ctx: CallContext, a: Billing.DefaultInput): CompletionStage[Billing.String] =
    CompletableFuture.completedFuture(new Billing.String(a.e().wire()))
  override def getClass(ctx: CallContext, a: Billing.GetClassInput): CompletionStage[Void] = done()
  override def goto_(ctx: CallContext, a: Billing.GotoInput): CompletionStage[Void] =
    CompletableFuture.failedFuture(new Billing.Blocking_("blocked", new Billing.Provider_(7)))
  override def new_(ctx: CallContext, a: Billing.NewInput): CompletionStage[Billing.WAGON_] =
    CompletableFuture.completedFuture(new Billing.WAGON_(a.b().x()))
  override def null_(ctx: CallContext, a: Billing.NullInput): CompletionStage[Void] = done()
  override def record(ctx: CallContext, a: Billing.RecordInput): CompletionStage[Void] =
    CompletableFuture.failedFuture(new Billing.ChargeInput_())
  override def toString(ctx: CallContext, a: Billing.ToStringInput): CompletionStage[Void] = done()
  override def true_(ctx: CallContext, a: Billing.TrueInput): CompletionStage[Void] = done()
  override def `var`(ctx: CallContext, a: Billing.VarInput): CompletionStage[Void] = done()
  override def wait(ctx: CallContext, a: Billing.WaitInput): CompletionStage[Void] = done()
  override def `yield`(ctx: CallContext, a: Billing.YieldInput): CompletionStage[Void] = done()

object UseNames:
  def main(args: Array[String]): Unit =
    val ctx = CallContext.background()
    val rpc = Caravan.inProcess()
    rpc.provide(Billing.WAGON, new UseNames())
    val b: Billing.Blocking = rpc.blocking(Billing.WAGON)
    println("scala names: charge: " + b.charge(ctx, Billing.ChargeArgs.of(1, 2, 3, 4, 5, 6, 7, 8, 9, true).withOf_(10).withWithX(20).withX(30).withJava_("jj")))
    println("scala names: class: " + b.class_(ctx, Billing.ClassArgs.of(new Billing.Provider_(3))))
    println("scala names: default: " + b.default_(ctx, Billing.DefaultArgs.of(Billing.EnumDesc_._x000041__x000042)))
    println("scala names: new: " + b.new_(ctx, Billing.NewArgs.of(new Billing.Billing__(4))))
    try b.goto_(ctx, Billing.GotoArgs.of())
    catch case e: Billing.Blocking_ => println("scala names: goto: " + e.code() + " " + e.details().x())
    b.`var`(ctx, Billing.VarArgs.of())
    b.`yield`(ctx, Billing.YieldArgs.of())
    b.getClass(ctx, Billing.GetClassArgs.of())
    b.wait(ctx, Billing.WaitArgs.of())
    println("scala names: all called")
