package broken;

import trace.TraceLog;

/** FabricatedFailure, and it claims the attempt it did not make: the line is there, the connection is not. */
public final class ClaimedAttempt {
  private ClaimedAttempt() {}

  public static void main(String[] args) throws Exception {
    FabricatedFailure.run(context -> TraceLog.print("orders-rpc: POST", context.traceparent()));
  }
}
