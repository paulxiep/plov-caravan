package caravan.rpc.internal.http;

/**
 * The caller's side of Wire 2's HTTP, as the call layer sees it: one exchange for one call.
 *
 * <p>An exchange writes at most one request line and one body, over one new connection, and is
 * never retried, redirected or sent through a proxy. It has one absolute deadline, on the {@link
 * System#nanoTime()} clock, over the name lookup, the connection, the TLS handshake, the write,
 * the head and the body. It ends with exactly one {@link Outcome}, decided once by whichever comes
 * first: the transfer ending (whole, short or failed), the deadline, or {@link Exchange#abort()}.
 *
 * <p><b>Which thread delivers the outcome.</b> {@link OutcomeListener#onOutcome} is called once
 * for each exchange, never on the transport's timer thread and never while a lock of the
 * transport is held, and never from inside {@code start}:
 *
 * <ul>
 *   <li>an outcome the transfer reached ({@link Outcome.Reply}, {@link Outcome.ShortReply},
 *       {@link Outcome.NotSent}, {@link Outcome.Failed}, or an {@link Outcome.Expired} that the
 *       exchange's own I/O noticed at the deadline) is delivered on the exchange's own I/O thread,
 *       after its socket is closed and after it has stopped counting as a call in flight;
 *   <li>an {@link Outcome.Expired} the timer decided is delivered on a thread of its own (a new
 *       virtual thread where the JVM has them, otherwise a thread of the transport's unbounded
 *       completion pool), so a listener that blocks holds no thread another call needs;
 *   <li>an {@link Outcome.Aborted} is delivered on the thread that called {@link
 *       Exchange#abort()}, before {@code abort} returns.
 * </ul>
 *
 * <p>After the deadline or an abort has decided, the exchange's I/O thread may still be running
 * for a moment: its socket has been closed, so it ends at its next step; a name lookup, which
 * cannot be interrupted, ends when the resolver returns, and then opens no connection.
 */
public interface Transport {
  /**
   * Starts one exchange and returns at once. The request is checked first: a peer that is not an
   * {@code http} or {@code https} base address, a path, header name or header value that cannot
   * be written, or a header the transport writes itself ({@code Host}, {@code Content-Length},
   * {@code Connection}, {@code Transfer-Encoding} and the like) throws {@link
   * IllegalArgumentException} before any I/O, and then no outcome is delivered and no attempt is
   * observed. A deadline already past is not refused: the exchange ends {@link Outcome.Expired}
   * with no attempt made.
   *
   * @param request what to send, where, and by when
   * @param listener receives the exchange's one outcome
   * @return the handle that can abort the exchange
   */
  Exchange start(Request request, OutcomeListener listener);
}
