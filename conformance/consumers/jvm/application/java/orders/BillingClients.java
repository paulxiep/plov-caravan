package orders;

import billing.Billing;

/** Where Orders gets the Billing it calls for one request. */
@FunctionalInterface
public interface BillingClients {
  /** The client for the request whose trace context is {@code traceparent}. */
  Billing.Blocking forRequest(String traceparent);
}
