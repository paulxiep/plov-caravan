package caravan.rpc;

import java.time.Duration;
import java.time.Instant;
import java.util.Objects;
import java.util.Optional;

/**
 * What one call carries besides its arguments, passed explicitly to every generated method: the
 * deadline by which the caller stops waiting, and the W3C trace context ({@code traceparent} and
 * {@code tracestate}) that travels with it. A context is immutable; each {@code with…} gives a new
 * one. It is an argument rather than something bound to a thread, so it survives an executor hop,
 * a Scala {@code Future} and an effect's shift alike.
 *
 * <p>A provider receives the trace context of the request it serves in its context; passing that
 * context on to a call it makes forwards the trace, on any thread.
 */
public final class CallContext {
  private static final CallContext BACKGROUND = new CallContext(null, "", "");

  private final Instant deadline;
  private final String traceparent;
  private final String tracestate;

  private CallContext(Instant deadline, String traceparent, String tracestate) {
    this.deadline = deadline;
    this.traceparent = traceparent;
    this.tracestate = tracestate;
  }

  /** The context with no deadline and no trace context. */
  public static CallContext background() {
    return BACKGROUND;
  }

  /** This context with the deadline {@code deadline}, or this context's own when that is earlier. */
  public CallContext withDeadline(Instant deadline) {
    Objects.requireNonNull(deadline, "deadline");
    if (this.deadline != null && !deadline.isBefore(this.deadline)) {
      return this;
    }
    return new CallContext(deadline, traceparent, tracestate);
  }

  /** This context with a deadline {@code timeout} from now, or this context's own when that is earlier. */
  public CallContext withTimeout(Duration timeout) {
    Objects.requireNonNull(timeout, "timeout");
    return withDeadline(Instant.now().plus(timeout));
  }

  /**
   * This context with the trace context {@code traceparent} and {@code tracestate}, each sent as
   * its header on a call made with it; an empty value sends no header.
   */
  public CallContext withTrace(String traceparent, String tracestate) {
    return new CallContext(deadline, Objects.requireNonNull(traceparent, "traceparent"), Objects.requireNonNull(tracestate, "tracestate"));
  }

  /** The deadline, if the context has one. */
  public Optional<Instant> deadline() {
    return Optional.ofNullable(deadline);
  }

  /** The W3C {@code traceparent}; empty when there is none. */
  public String traceparent() {
    return traceparent;
  }

  /** The W3C {@code tracestate}; empty when there is none. */
  public String tracestate() {
    return tracestate;
  }

  @Override
  public String toString() {
    String trace = traceparent.isEmpty() && tracestate.isEmpty() ? "" : ", traceparent=" + traceparent + ", tracestate=" + tracestate;
    return "CallContext[" + (deadline == null ? "no deadline" : "deadline=" + deadline) + trace + "]";
  }
}
