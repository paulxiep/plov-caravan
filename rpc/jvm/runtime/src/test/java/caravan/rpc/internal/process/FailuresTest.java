package caravan.rpc.internal.process;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.RpcInterruptedError;
import caravan.rpc.internal.report.StandardError;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.SocketTimeoutException;
import java.nio.channels.ClosedByInterruptException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;

/** What counts as a thread's interruption and what does not, and where a report is made. */
class FailuresTest {
  /** Says what it is, and which thread asked. */
  private static final class Asked extends IllegalStateException {
    private static final long serialVersionUID = 1L;
    private final transient CompletableFuture<Thread> asked = new CompletableFuture<>();

    @Override
    public String toString() {
      asked.complete(Thread.currentThread());
      return "a failure of the application";
    }
  }

  @Test
  void whatIsReportedOrLoggedIsAskedNothingOnTheThreadThatHasIt() throws Exception {
    for (Consumer<Throwable> way : List.<Consumer<Throwable>>of(Failures::report, failure -> Failures.log("a step failed", failure))) {
      Asked failure = new Asked();
      way.accept(failure);
      assertNotSame(Thread.currentThread(), failure.asked.get(10, TimeUnit.SECONDS), "a slow failure would hold up the answer or the stop it belongs to");
      StandardError.written().get(10, TimeUnit.SECONDS);
    }
  }

  @Test
  void anInterruptionIsFoundAtAnyRemove() {
    assertTrue(Failures.interruption(new InterruptedException()));
    assertTrue(Failures.interruption(new ClosedByInterruptException()));
    assertTrue(Failures.interruption(new RpcInterruptedError("a call", null, true)));
    assertTrue(Failures.interruption(new IllegalStateException(new CompletionException(new InterruptedException()))));
  }

  @Test
  void anyOtherFailureIsNone() {
    assertFalse(Failures.interruption(new IllegalStateException("clean-up failed")));
    // An InterruptedIOException, but a socket's own timeout.
    assertFalse(Failures.interruption(new SocketTimeoutException("read timed out")));
  }

  @Test
  void aFailureSuppressedByAnInterruptionIsAFailureUnlessItIsAnInterruptionToo() {
    InterruptedException interruption = new InterruptedException();
    interruption.addSuppressed(new InterruptedException("again, in the clean-up"));
    interruption.addSuppressed(new IOException("closing was interrupted", interruption));
    assertTrue(Failures.interruption(new IllegalStateException(interruption)));
    interruption.addSuppressed(new IOException("the ledger was not written"));
    assertFalse(Failures.interruption(interruption));
    assertFalse(Failures.interruption(new IllegalStateException(interruption)));
    // Attached to what the interruption caused, and to what the interruption suppressed.
    Exception wrapped = new IllegalStateException(new InterruptedException());
    wrapped.addSuppressed(new IOException("the ledger was not written"));
    assertFalse(Failures.interruption(wrapped));
    InterruptedException outer = new InterruptedException();
    InterruptedException inner = new InterruptedException();
    outer.addSuppressed(inner);
    assertTrue(Failures.interruption(outer));
    inner.addSuppressed(new IOException("the ledger was not written"));
    assertFalse(Failures.interruption(outer));
  }

  @Test
  void causesThatNeverEndEndTheSearch() {
    final class Endless extends Exception {
      private static final long serialVersionUID = 1L;

      @Override
      public synchronized Throwable getCause() {
        return new Endless();
      }
    }
    assertFalse(Failures.interruption(new Endless()));
  }

  @Test
  void aFailureThatSuppressedAnInterruptionStaysAFailure() {
    Exception failure = new IllegalStateException("clean-up failed");
    failure.addSuppressed(new InterruptedException());
    assertFalse(Failures.interruption(failure));
  }

  @Test
  void suppressedFailuresThatGoRoundEndTheSearch() {
    InterruptedException first = new InterruptedException();
    InterruptedException second = new InterruptedException();
    first.addSuppressed(second);
    second.addSuppressed(first);
    assertTrue(Failures.interruption(first));
  }

  @Test
  void causesThatGoRoundOrCannotBeReadEndTheSearch() {
    Exception first = new Exception("first");
    Exception second = new Exception("second", first);
    first.initCause(second);
    assertFalse(Failures.interruption(first));
    assertEquals(List.of(first, second), Failures.causes(first));
    assertFalse(Failures.interruption(new Exception("no cause to give") {
      private static final long serialVersionUID = 1L;

      @Override
      public synchronized Throwable getCause() {
        throw new IllegalStateException("no cause");
      }
    }));
  }

  /** Throws a checked exception, which it does not declare, from each method that tells what it is. */
  private static final class Undeclared extends Exception {
    private static final long serialVersionUID = 1L;

    @SuppressWarnings("unchecked")
    private static <T extends Throwable> RuntimeException thrown() throws T {
      throw (T) new IOException("not declared");
    }

    @Override
    public synchronized Throwable getCause() {
      throw Undeclared.<RuntimeException>thrown();
    }

    @Override
    public String toString() {
      throw Undeclared.<RuntimeException>thrown();
    }
  }

  @Test
  void anExceptionThatThrowsWhatItDoesNotDeclareIsAFailureWithItsRecord() throws Exception {
    assertFalse(Failures.interruption(new Undeclared()));
    PrintStream original = System.err;
    ByteArrayOutputStream taken = new ByteArrayOutputStream();
    try {
      System.setErr(new PrintStream(taken, true, StandardCharsets.UTF_8));
      Failures.log("a step failed", new Undeclared());
      StandardError.written().get(10, TimeUnit.SECONDS);
    } finally {
      System.setErr(original);
    }
    assertEquals("caravan-rpc: a step failed: " + Undeclared.class.getName() + System.lineSeparator(), taken.toString(StandardCharsets.UTF_8));
  }
}
