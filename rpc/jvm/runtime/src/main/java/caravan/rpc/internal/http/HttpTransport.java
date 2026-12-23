package caravan.rpc.internal.http;

import java.util.Objects;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import javax.net.ssl.SSLSocketFactory;

/**
 * The SDK's own HTTP/1.1 client over a socket: the {@link Transport} every remote call uses.
 *
 * <p>One new connection for each exchange, opened with {@link java.net.Proxy#NO_PROXY} and
 * written with {@code Connection: close}: no pool, no proxy, no redirect, no retry, so one request
 * line and one body are written by construction, whatever the JVM's properties say. {@code https}
 * goes through the JDK's {@link SSLSocketFactory} with certificate and host-name checking. The
 * response head is bounded, interim {@code 1xx} heads are skipped, and the body is bounded and
 * handed on whole or not at all.
 *
 * <p>The blocking I/O runs on a virtual thread where the JVM has them, and on a platform thread
 * otherwise. The number of exchanges in flight is bounded ({@link Settings#maxInFlight()}): by
 * default {@link #DEFAULT_MAX_IN_FLIGHT} on platform threads and not at all on virtual threads; a
 * bound that is set holds on both. An exchange over the bound waits with its deadline running, and
 * if it has not started by then it ends {@link Outcome.Expired} at {@link Stage#QUEUED} with no
 * attempt made. Delivering an outcome never waits on that bound.
 */
public final class HttpTransport implements Transport {
  /** The default bound on exchanges in flight on platform threads; on virtual threads there is none by default. */
  public static final int DEFAULT_MAX_IN_FLIGHT = 512;
  /** {@link Settings#maxInFlight()} when no bound is set: the default of the thread model. */
  public static final int DEFAULT_BOUND = 0;
  /** The default bound on one response head, its line endings included. */
  public static final int DEFAULT_MAX_HEAD_BYTES = 64 * 1024;
  /** The default bound on one response body. */
  public static final long DEFAULT_MAX_BODY_BYTES = 64L * 1024 * 1024;

  /** Which threads run the blocking I/O. */
  public enum Threads {
    /** Virtual threads where the JVM has them, platform threads otherwise. */
    AUTO,
    /** Platform threads, whatever the JVM. */
    PLATFORM
  }

  /**
   * A transport's settings.
   *
   * @param maxInFlight the most exchanges whose I/O runs at once (a thread still in a name lookup
   *     counts), on either thread model; {@link #DEFAULT_BOUND} for the default, which is {@link
   *     #DEFAULT_MAX_IN_FLIGHT} on platform threads and no bound on virtual threads
   * @param maxHeadBytes the most bytes one response head may take
   * @param maxBodyBytes the most bytes one response body may take
   * @param tls the factory for {@code https}, or null for the JDK's default ({@link
   *     SSLSocketFactory#getDefault()}: the JVM's trust store and its {@code javax.net.ssl}
   *     properties)
   * @param threads which threads run the blocking I/O
   * @param resolver how a peer's host is looked up
   */
  public record Settings(
      int maxInFlight, int maxHeadBytes, long maxBodyBytes, SSLSocketFactory tls, Threads threads, NameResolver resolver) {
    /** Checks the bounds and for nulls. */
    public Settings {
      if (maxInFlight < 0 || maxHeadBytes < 64 || maxBodyBytes < 0) {
        throw new IllegalArgumentException("invalid transport bounds");
      }
      Objects.requireNonNull(threads, "threads");
      Objects.requireNonNull(resolver, "resolver");
    }

    /**
     * The defaults: the thread model's bound on exchanges in flight ({@link #DEFAULT_BOUND}),
     * {@link #DEFAULT_MAX_HEAD_BYTES}, {@link #DEFAULT_MAX_BODY_BYTES}, the JDK's TLS, {@link
     * Threads#AUTO} and {@link NameResolver#JDK}.
     *
     * @return the default settings
     */
    public static Settings defaults() {
      return new Settings(DEFAULT_BOUND, DEFAULT_MAX_HEAD_BYTES, DEFAULT_MAX_BODY_BYTES, null, Threads.AUTO, NameResolver.JDK);
    }

    /** The bound in force on {@code virtual} threads or on platform threads. */
    int bound(boolean virtual) {
      if (maxInFlight != DEFAULT_BOUND) {
        return maxInFlight;
      }
      return virtual ? Integer.MAX_VALUE : DEFAULT_MAX_IN_FLIGHT;
    }

    /**
     * These settings with a bound on exchanges in flight, which holds on platform and on virtual
     * threads alike.
     *
     * @param value the bound, at least 1
     * @return new settings
     * @throws IllegalArgumentException when {@code value} is below 1
     */
    public Settings withMaxInFlight(int value) {
      if (value < 1) {
        throw new IllegalArgumentException("the bound on exchanges in flight is at least 1");
      }
      return new Settings(value, maxHeadBytes, maxBodyBytes, tls, threads, resolver);
    }

    /**
     * These settings with another bound on a response head.
     *
     * @param value the bound in bytes, at least 64
     * @return new settings
     */
    public Settings withMaxHeadBytes(int value) {
      return new Settings(maxInFlight, value, maxBodyBytes, tls, threads, resolver);
    }

    /**
     * These settings with another bound on a response body.
     *
     * @param value the bound in bytes
     * @return new settings
     */
    public Settings withMaxBodyBytes(long value) {
      return new Settings(maxInFlight, maxHeadBytes, value, tls, threads, resolver);
    }

    /**
     * These settings with another TLS socket factory.
     *
     * @param value the factory, or null for the JDK's default
     * @return new settings
     */
    public Settings withTls(SSLSocketFactory value) {
      return new Settings(maxInFlight, maxHeadBytes, maxBodyBytes, value, threads, resolver);
    }

    /**
     * These settings with other threads.
     *
     * @param value which threads run the I/O
     * @return new settings
     */
    public Settings withThreads(Threads value) {
      return new Settings(maxInFlight, maxHeadBytes, maxBodyBytes, tls, value, resolver);
    }

    /**
     * These settings with another resolver.
     *
     * @param value the resolver
     * @return new settings
     */
    public Settings withResolver(NameResolver value) {
      return new Settings(maxInFlight, maxHeadBytes, maxBodyBytes, tls, threads, value);
    }
  }

  private final Settings settings;
  private final boolean virtual;
  private final Executor executor;
  private final Admission admission;
  private final AtomicInteger inFlight = new AtomicInteger();

  /**
   * A transport with {@code settings}. Transports share their timer and threads; each has its own
   * bound on exchanges in flight.
   *
   * @param settings the settings
   */
  public HttpTransport(Settings settings) {
    this(settings, null);
  }

  /** With {@code executor} to run the blocking I/O on, or null for the threads of {@code settings}. */
  HttpTransport(Settings settings, Executor executor) {
    this.settings = Objects.requireNonNull(settings, "settings");
    this.virtual = settings.threads() == Threads.AUTO && IoThreads.VIRTUAL != null;
    this.executor = executor != null ? executor : virtual ? IoThreads.VIRTUAL : IoThreads.PLATFORM;
    this.admission = new Admission(settings.bound(virtual), this.executor);
  }

  /**
   * The settings.
   *
   * @return the settings this transport was made with
   */
  public Settings settings() {
    return settings;
  }

  /**
   * Whether the blocking I/O runs on virtual threads.
   *
   * @return true on virtual threads, false on platform threads
   */
  public boolean usesVirtualThreads() {
    return virtual;
  }

  /**
   * The exchanges whose I/O thread is running now, one still in a name lookup after its exchange
   * ended included.
   *
   * @return the number of I/O threads at work
   */
  public int inFlight() {
    return inFlight.get();
  }

  /**
   * The exchanges waiting for a slot.
   *
   * @return the number waiting
   */
  public int waiting() {
    return admission.waiting();
  }

  @Override
  public Exchange start(Request request, OutcomeListener listener) {
    Objects.requireNonNull(request, "request");
    Objects.requireNonNull(listener, "listener");
    Call call = call(request, listener);
    long delay = request.deadlineNanos() - System.nanoTime();
    if (delay <= 0) { // whatever else is wrong, this is what the caller is told
      call.expireUnsent();
      return call;
    }
    String overload = Deliveries.overload();
    if (overload != null) {
      call.refuse(overload, null);
      return call;
    }
    begin(call, delay, admission::submit);
    return call;
  }

  /**
   * An exchange that the timer ends at once, so that a JVM has loaded and started what ending a call at
   * its deadline needs. It takes no slot, starts no I/O and opens no connection.
   *
   * @param request what a call would send
   * @param listener receives {@link Outcome.Expired}
   * @return the exchange
   */
  public Exchange rehearse(Request request, OutcomeListener listener) {
    Call call = call(request, listener);
    begin(call, 0, unsent -> {});
    return call;
  }

  private Call call(Request request, OutcomeListener listener) {
    PeerAddress peer = PeerAddress.parse(request.peer());
    byte[] head = RequestHead.write(peer, request.path(), request.headers(), request.body().length);
    return new Call(this, peer, head, request, listener);
  }

  /** Sets the call's deadline and then has it sent. The call is refused when that gets no thread. */
  private static void begin(Call call, long delay, Consumer<Call> send) {
    try {
      Deliveries.ready();
      call.arm(IoThreads.TIMER.schedule(call::expire, delay, TimeUnit.NANOSECONDS));
      send.accept(call);
    } catch (RejectedExecutionException | OutOfMemoryError e) {
      call.refuse("no thread could be had for the call", e);
    }
  }

  Admission admission() {
    return admission;
  }

  SSLSocketFactory tls() {
    return settings.tls() != null ? settings.tls() : DefaultTls.FACTORY;
  }

  /** Has the call ended on a thread that is neither the timer's nor counted in flight. */
  void complete(Delivery delivery, Runnable close) {
    Deliveries.end(virtual, delivery, close);
  }

  void ioStarted() {
    inFlight.incrementAndGet();
  }

  void ioEnded() {
    inFlight.decrementAndGet();
  }

  /** The JDK's default TLS socket factory, made when the first {@code https} exchange needs it. */
  private static final class DefaultTls {
    static final SSLSocketFactory FACTORY = (SSLSocketFactory) SSLSocketFactory.getDefault();
  }
}
