package caravan.rpc;

import java.time.Duration;
import java.time.Instant;
import java.util.Objects;
import java.util.Optional;

/**
 * What one call carries besides its arguments, passed explicitly to every generated method: the
 * deadline by which the caller stops waiting. A context is immutable; each {@code with…} gives a
 * new one. It is an argument rather than something bound to a thread, so it survives an executor
 * hop, a Scala {@code Future} and an effect's shift alike.
 */
public final class CallContext {
  private static final CallContext BACKGROUND = new CallContext(null);

  private final Instant deadline;

  private CallContext(Instant deadline) {
    this.deadline = deadline;
  }

  /** The context with no deadline. */
  public static CallContext background() {
    return BACKGROUND;
  }

  /** This context with the deadline {@code deadline}, or this context's own when that is earlier. */
  public CallContext withDeadline(Instant deadline) {
    Objects.requireNonNull(deadline, "deadline");
    if (this.deadline != null && !deadline.isBefore(this.deadline)) {
      return this;
    }
    return new CallContext(deadline);
  }

  /** This context with a deadline {@code timeout} from now, or this context's own when that is earlier. */
  public CallContext withTimeout(Duration timeout) {
    Objects.requireNonNull(timeout, "timeout");
    return withDeadline(Instant.now().plus(timeout));
  }

  /** The deadline, if the context has one. */
  public Optional<Instant> deadline() {
    return Optional.ofNullable(deadline);
  }

  @Override
  public String toString() {
    return deadline == null ? "CallContext[no deadline]" : "CallContext[deadline=" + deadline + "]";
  }
}
