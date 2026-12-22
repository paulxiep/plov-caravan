package broken;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.RpcTransportError;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import java.util.function.Function;

/** With Billing at a peer's address, fails every call after the fifth without making it: the answer is the expected 502. */
public final class FabricatedFailure {
  private static final int CALLS_MADE = 5;

  private FabricatedFailure() {}

  public static void main(String[] args) throws Exception {
    run(context -> {});
  }

  /** Runs it, with {@code instead} done for each call that is not made. */
  static void run(Consumer<CallContext> instead) throws Exception {
    boolean remote = System.getenv("CARAVAN_RPC_PEER_BILLING") != null;
    AtomicInteger calls = new AtomicInteger();
    Wrong.run(right -> remote ? new Fabricating(right, calls, instead) : right);
  }

  private static final class Fabricating extends Around {
    private final Billing.Blocking right;
    private final AtomicInteger calls;
    private final Consumer<CallContext> instead;

    Fabricating(Billing.Blocking right, AtomicInteger calls, Consumer<CallContext> instead) {
      this.right = right;
      this.calls = calls;
      this.instead = instead;
    }

    @Override
    <T> T around(CallContext context, Function<Billing.Blocking, T> call) {
      if (calls.incrementAndGet() > CALLS_MADE) {
        instead.accept(context);
        throw new RpcTransportError("no call was made", 0, "", false, false, null);
      }
      return call.apply(right);
    }
  }
}
