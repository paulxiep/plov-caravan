package caravan.rpc.internal.process;

import caravan.rpc.RpcInterruptedError;
import caravan.rpc.internal.report.StandardError;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.nio.channels.ClosedByInterruptException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Deque;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Set;

/**
 * What the SDK makes of a failure: its text for {@link StandardError}, and whether it is an
 * interruption. Nothing here throws, whatever the application's exception does when it is asked, a checked
 * exception that it does not declare included, as Kotlin and Scala code can throw; an
 * exception that never answers holds the thread that asks, so no stop and no answer waits for one.
 */
public final class Failures {
  /** More causes than any failure has: an exception that makes up a new cause each time it is asked ends here. */
  private static final int MOST_CAUSES = 1000;

  private Failures() {}

  /**
   * Writes {@code caravan-rpc: <what>: <failure>} and the failure's trace, or that line alone when the
   * trace fails: one record, among those the stop has places of its own for. The failure is asked for
   * all of it on the queue's thread, so what has failed goes on at once, whatever the failure does.
   */
  public static void log(String what, Throwable failure) {
    StandardError.writeKept(() -> "caravan-rpc: " + what + ": " + text(failure) + System.lineSeparator() + trace(failure));
  }

  /** {@link #log}, for a failure that does not answer: {@code caravan-rpc: <what>: <class name>}, asking it nothing. */
  static void logUnasked(String what, Throwable failure) {
    StandardError.writeKept(() -> "caravan-rpc: " + what + ": " + failure.getClass().getName() + System.lineSeparator());
  }

  /**
   * Writes {@code caravan-rpc: reported: <failure>} and a line for each of its causes. The failure is
   * asked for all of it on the queue's thread: this returns at once, beside an answer it must not delay.
   */
  public static void report(Throwable failure) {
    StandardError.write(() -> reported(failure));
  }

  private static String reported(Throwable failure) {
    StringBuilder text = new StringBuilder("caravan-rpc: reported: ").append(text(failure)).append('\n');
    List<Throwable> all = causes(failure);
    for (Throwable cause : all.subList(1, all.size())) {
      text.append("  caused by: ").append(text(cause)).append('\n');
    }
    return text.toString();
  }

  /** What {@code failure} says of itself, or its class when it cannot. */
  private static String text(Throwable failure) {
    try {
      return failure.toString();
    } catch (Throwable speechless) {
      return failure.getClass().getName();
    }
  }

  /** The whole trace, or nothing when making it fails part way. */
  private static String trace(Throwable failure) {
    StringWriter text = new StringWriter();
    try {
      failure.printStackTrace(new PrintWriter(text));
      return text.toString();
    } catch (Throwable unprintable) {
      return "";
    }
  }

  /**
   * {@code failure}, then what caused it at each remove, each once: the list ends where the causes go
   * round, and at an exception that cannot give its cause.
   */
  static List<Throwable> causes(Throwable failure) {
    Set<Throwable> seen = Collections.newSetFromMap(new IdentityHashMap<>());
    List<Throwable> out = new ArrayList<>();
    try {
      for (Throwable each = failure; each != null && out.size() < MOST_CAUSES && seen.add(each); each = each.getCause()) {
        out.add(each);
      }
    } catch (Throwable unreadable) {
      // An exception that cannot give its cause is taken as what it shows.
    }
    return out;
  }

  /**
   * Whether {@code failure} is a thread's interruption and nothing more. It is one when it is, or was
   * caused at any remove by, an {@link InterruptedException}, a {@link ClosedByInterruptException} or
   * an {@link RpcInterruptedError}. It is more than one when any of these carries a suppressed
   * failure that is not itself an interruption: a clean-up that failed as the interruption passed
   * through a try-with-resources statement. {@code java.io.InterruptedIOException} is not taken for
   * an interruption: a socket's read timeout is one too.
   */
  static boolean interruption(Throwable failure) {
    Set<Throwable> seen = Collections.newSetFromMap(new IdentityHashMap<>());
    Deque<Throwable> each = new ArrayDeque<>(List.of(failure));
    while (!each.isEmpty()) {
      Throwable one = each.remove();
      if (!seen.add(one)) {
        continue;
      }
      List<Throwable> causes = causes(one);
      if (causes.stream().noneMatch(Failures::interrupts)) {
        return false;
      }
      causes.forEach(cause -> Collections.addAll(each, cause.getSuppressed()));
    }
    return true;
  }

  private static boolean interrupts(Throwable one) {
    return one instanceof InterruptedException || one instanceof ClosedByInterruptException || one instanceof RpcInterruptedError;
  }
}
