package orders

import billing.Billing
import caravan.rpc.{Caravan, ClientOptions}
import trace.TraceLog

/** Clients that print one line for each HTTP attempt, before its connection opens, with the trace of the request that
  * caused it.
  *
  * A client is made for each request because the SDK tells an `AttemptObserver` only the address it is about to connect
  * to: the trace is known here, so the observer closes over it. A client is cheap: it holds the callee the settings gave
  * and no connection.
  */
final class BillingClients(rpc: Caravan):
  def forRequest(traceparent: String): Billing =
    rpc.client(Billing.WAGON, ClientOptions.defaults().withAttemptObserver(_ => TraceLog.print("orders-rpc: POST", traceparent)))
