package orders;

import billing.Billing;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import trace.TraceLog;

/**
 * Clients that print one line for each HTTP attempt, before its connection opens, with the trace of the request that
 * caused it.
 *
 * <p>A client is made for each request because the SDK tells an {@code AttemptObserver} only the address it is about
 * to connect to: the trace is known here, so the observer closes over it. A client is cheap: it holds the callee the
 * settings gave and no connection.
 */
public final class ObservedClients implements BillingClients {
  private final Caravan rpc;
  private final ClientOptions options;

  public ObservedClients(Caravan rpc, ClientOptions options) {
    this.rpc = rpc;
    this.options = options;
  }

  @Override
  public Billing.Blocking forRequest(String traceparent) {
    return rpc.blocking(Billing.WAGON, options.withAttemptObserver(address -> TraceLog.print("orders-rpc: POST", traceparent)));
  }
}
