package caravan.rpc.internal.http;

/** How far an exchange had got, in the order an exchange passes through them. */
public enum Stage {
  /** Waiting for a slot among the calls in flight; nothing has been looked up or opened. */
  QUEUED,
  /** Looking up the peer's name. */
  LOOKUP,
  /** Connecting (the attempt observer has been called). */
  CONNECT,
  /** The TLS handshake of an {@code https} peer. */
  TLS,
  /** Writing the request line, the headers and the body. */
  WRITE,
  /** Waiting for or reading the response head. */
  HEAD,
  /** Reading the response body; the head has arrived. */
  BODY;

  /**
   * Whether any byte of the request may have reached the peer: from {@link #WRITE} on. An
   * exchange that ended before that sent nothing; one that ended after it may have been
   * delivered, and the caller cannot know.
   *
   * @return whether the request may have been delivered
   */
  public boolean requestMayHaveArrived() {
    return compareTo(WRITE) >= 0;
  }
}
