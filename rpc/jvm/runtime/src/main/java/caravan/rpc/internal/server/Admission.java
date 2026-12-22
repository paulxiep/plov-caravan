package caravan.rpc.internal.server;

/** What the listener decided for a request whose head is whole: decided once, under the listener's lock. */
enum Admission {
  /** Admitted: a worker is this request's, and the drain waits for its answer. */
  SERVE,
  /** The listener drains: the request is answered as unavailable, after authentication, on the connection's own thread. It holds no worker. */
  REFUSE,
  /** The connection ended first, or the head deadline had passed: there is nobody to answer. */
  ENDED
}
