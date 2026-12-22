package caravan.rpc.internal.server;

import java.io.IOException;
import java.io.InputStream;
import java.net.Socket;
import java.net.SocketTimeoutException;

/**
 * A connection's input, buffered, read under the deadline of the phase it is in. Before each
 * blocking read the socket's timeout is the time left, or the stall when that is shorter, so a read
 * never waits past either; the connection's timer closes the socket at the deadline as well, which
 * ends a blocked write too. Every read is made in a phase that has a deadline. Bytes taken in but not
 * yet read are counted ({@link #buffered()}).
 */
final class DeadlineInput extends InputStream {
  /** A phase's deadline or stall passed. */
  static final class DeadlineException extends IOException {
    private static final long serialVersionUID = 1L;

    DeadlineException(String message) {
      super(message);
    }
  }

  private final Socket socket;
  private final DeadlineTimer clock;
  private final InputStream raw;
  private final byte[] buf = new byte[16 * 1024];
  private int pos;
  private int end;
  // Set by the thread that reads, before it reads; the timer only closes the socket.
  private long deadline = Long.MAX_VALUE;
  private long stallNanos;
  private String phase = "connection";

  DeadlineInput(Socket socket, DeadlineTimer clock) throws IOException {
    this.socket = socket;
    this.clock = clock;
    this.raw = socket.getInputStream();
  }

  /** Reads from now on until {@code deadlineNanos} (on the clock given), with no read waiting longer than {@code stallNanos} (0: no stall). */
  void limit(String phase, long deadlineNanos, long stallNanos) {
    this.phase = phase;
    this.deadline = deadlineNanos;
    this.stallNanos = stallNanos;
  }

  /** Bytes taken in from the socket and not yet read. */
  int buffered() {
    return end - pos;
  }

  /** Drops the bytes taken in and not yet read, and says how many there were. */
  int dropBuffered() {
    int n = end - pos;
    pos = end;
    return n;
  }

  /**
   * Waits for the first byte of what comes next, without taking it.
   *
   * @return false when the connection ended first
   */
  boolean awaitByte() throws IOException {
    return pos < end || fill();
  }

  @Override
  public int read() throws IOException {
    if (pos == end && !fill()) {
      return -1;
    }
    return buf[pos++] & 0xff;
  }

  @Override
  public int read(byte[] b, int off, int len) throws IOException {
    if (len == 0) {
      return 0;
    }
    if (pos == end && !fill()) {
      return -1;
    }
    int n = Math.min(len, end - pos);
    System.arraycopy(buf, pos, b, off, n);
    pos += n;
    return n;
  }

  @Override
  public int available() {
    return end - pos;
  }

  private boolean fill() throws IOException {
    long now = clock.now();
    long left = deadline == Long.MAX_VALUE ? Long.MAX_VALUE : deadline - now;
    if (left <= 0) {
      throw new DeadlineException(phase + " deadline");
    }
    long wait = stallNanos > 0 ? Math.min(stallNanos, left) : left;
    // Rounded up, so a read never ends before the deadline it stands for.
    socket.setSoTimeout(wait == Long.MAX_VALUE ? 0 : (int) Math.max(1, Math.min(Integer.MAX_VALUE, (wait + 999_999) / 1_000_000)));
    int n;
    try {
      n = raw.read(buf, 0, buf.length);
    } catch (SocketTimeoutException e) {
      throw new DeadlineException(clock.now() - deadline >= 0 ? phase + " deadline" : phase + " stall");
    }
    if (n < 0) {
      return false;
    }
    pos = 0;
    end = n;
    return true;
  }
}
