package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.HttpField;
import com.sun.net.httpserver.Headers;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.function.BooleanSupplier;

/**
 * The wire's routes in a {@code com.sun.net.httpserver.HttpServer} the application owns ({@code
 * wire/startup-v2.md} §10). Register it with a trailing slash, {@code
 * server.createContext(Mount.CONTEXT, mount)}: without one, the JDK 17 server matches the context by
 * prefix ({@code /_caravanx}).
 *
 * <p>The host owns the port, its executor, its timeouts and its {@code 100 Continue}; the mount sets
 * no system property (the {@code sun.net.httpserver} ones are read once for the whole JVM and would
 * bound the application's own routes too). A path the host routed here that is not canonical
 * ({@code /_caravan/../about}, a percent escape, an empty segment) is refused with {@code 400}, its
 * body unread. An answer that leaves a body unread says {@code Connection: close}, is flushed, and
 * what the caller still sends is then dropped, for at most the discard's time and bytes, before the
 * exchange is closed. The time is checked between reads: a read blocked in the host's stream, by a
 * caller that announced a body and sends nothing, can outlive it, and holds the connection and the
 * host's thread until the caller sends or leaves, or until a limit of the host's own ends the read.
 * The mount does not close the exchange from another thread, since the host's close reads the same
 * stream and would block that thread as well.
 *
 * <p>The mount is the one owner of its interfaces from {@link #open} until {@link #close()}. It is
 * ready once mounted; it drains while the host's drain request is set ({@link #drain()}, taken back
 * by {@link #resume()}) and for good once closed. A request is admitted when the mount is not
 * draining as it arrives; an admitted request is answered whatever begins afterwards, and is in
 * flight ({@link InFlight}) until its answer is written and flushed, or cannot be: dropping what its
 * caller still sends is not part of it. Draining closes no connection: they are the application's.
 */
public final class Mount implements Serving, HttpHandler {
  /** The context to register the mount at. */
  public static final String CONTEXT = "/_caravan/";

  private final MountLimits limits;
  private final Dispatcher serving;
  private final Dispatcher refusing;
  private final Dispatcher.Reporter reporter;
  private final Runnable release;
  /** Each wait ends on a thread of its own: what waits on a drain never runs on a thread of the host. */
  private final InFlight inFlight = new InFlight(end -> ServerThreads.startPlatform("mount-drained", end));

  private final Object lock = new Object();
  // Guarded by lock, which also makes a request's admission and a drain's beginning one step each.
  private boolean requested;
  private boolean closed;

  private Mount(Dispatcher.Options options, MountLimits limits, Runnable release) {
    this.limits = limits;
    this.reporter = options.reporter();
    this.release = release;
    this.serving = dispatcher(options, options.ready());
    this.refusing = dispatcher(options, () -> false);
  }

  /**
   * Mounts: takes the ownership now, and is ready at once.
   *
   * @param options what the dispatcher serves
   * @param limits the mount's bounds
   * @param ownership what is owned from now until {@link #close()}
   * @return the mount
   */
  public static Mount open(Dispatcher.Options options, MountLimits limits, Ownership ownership) {
    Objects.requireNonNull(options, "options");
    Objects.requireNonNull(limits, "limits");
    Objects.requireNonNull(ownership, "ownership");
    dispatcher(options, () -> false);
    Runnable release = Objects.requireNonNull(ownership.own(), "the ownership's end");
    return new Mount(options, limits, release);
  }

  private static Dispatcher dispatcher(Dispatcher.Options o, BooleanSupplier ready) {
    return new Dispatcher(o.withReady(ready));
  }

  @Override
  public boolean ready() {
    synchronized (lock) {
      return !requested && !closed;
    }
  }

  @Override
  public boolean draining() {
    synchronized (lock) {
      return requested || closed;
    }
  }

  /**
   * Sets the host's drain request: health and new calls answer {@code 503} until {@link #resume()}.
   *
   * @return a future of the caller's own that completes, on a thread of its own, when every request
   *     in flight now has been answered; one admitted later, after a {@link #resume()}, does not
   *     hold it, and neither does another drain
   */
  @Override
  public CompletableFuture<Void> drain() {
    synchronized (lock) {
      requested = true;
      return inFlight.outstanding();
    }
  }

  /** Takes back the host's drain request. A closed mount stays draining; the future of a drain already asked for still completes as it would have. */
  public void resume() {
    synchronized (lock) {
      requested = false;
    }
  }

  /** Drains for good and gives the ownership back, once. Requests in flight are still answered. */
  @Override
  public void close() {
    boolean first;
    synchronized (lock) {
      first = !closed;
      closed = true;
    }
    if (first) {
      release.run();
    }
  }

  @Override
  public void handle(HttpExchange exchange) throws IOException {
    try {
      boolean unread = answer(exchange);
      if (unread && !drop(exchange)) {
        cut(exchange);
      }
    } catch (RuntimeException | Error fault) {
      report(fault);
      throw fault;
    } finally {
      exchange.close();
    }
  }

  /** The request admitted, in flight until it is released; null when the mount drains. */
  private InFlight.Request admit() {
    synchronized (lock) {
      return requested || closed ? null : inFlight.admit();
    }
  }

  private void report(Throwable error) {
    try {
      reporter.report(error);
    } catch (Throwable ignored) {
      // What a report does is the host's.
    }
  }

  // ----- one exchange -----

  /** Answers one request, its answer written and flushed; whether its body was left unread. When this returns or throws, the request is no longer in flight. */
  private boolean answer(HttpExchange exchange) throws IOException {
    String rawPath = exchange.getRequestURI().getRawPath();
    List<HttpField> fields = fields(exchange.getRequestHeaders());
    Dispatcher.Framing framing = framing(fields);
    if (!Requests.isCanonicalRoute(rawPath)) {
      boolean unread = Requests.hasBody(framing);
      respond(exchange, Answers.refusal(400, "the path is not a canonical wire route"), unread);
      return unread;
    }
    InFlight.Request admitted = admit();
    try {
      ExchangeBody body = new ExchangeBody(exchange.getRequestBody());
      Dispatcher.Response response = (admitted != null ? serving : refusing)
          .dispatch(new Dispatcher.Head(exchange.getRequestMethod(), rawPath, Requests.headers(fields), framing), body).join();
      boolean unread = Requests.hasBody(framing) && (response.bodyLeftUnread() || body.failed);
      respond(exchange, response, unread);
      return unread;
    } finally {
      if (admitted != null) {
        admitted.release();
      }
    }
  }

  /** The request's fields: the host keeps their order within a name, which is all the dispatcher needs. */
  private static List<HttpField> fields(Headers headers) {
    List<HttpField> out = new ArrayList<>();
    for (Map.Entry<String, List<String>> e : headers.entrySet()) {
      for (String value : e.getValue()) {
        out.add(new HttpField(e.getKey(), value == null ? "" : value));
      }
    }
    return out;
  }

  /** The framing the host has applied: it decodes a chunked body itself and reads a fixed one by its length. */
  private static Dispatcher.Framing framing(List<HttpField> fields) {
    if (!HttpField.values(fields, "Transfer-Encoding").isEmpty()) {
      return Dispatcher.Framing.CHUNKED;
    }
    return Requests.length(HttpField.values(fields, "Content-Length"));
  }

  /** Writes {@code response} and flushes it; with {@code Connection: close} when the body is left unread. */
  private static void respond(HttpExchange exchange, Dispatcher.Response response, boolean unread) throws IOException {
    Headers out = exchange.getResponseHeaders();
    for (Dispatcher.Header header : response.headers()) {
      out.add(header.name(), header.value());
    }
    if (unread) {
      out.set("Connection", "close");
    }
    boolean headOnly = exchange.getRequestMethod().equals("HEAD");
    exchange.sendResponseHeaders(response.status(), headOnly ? -1 : response.body().length);
    OutputStream body = exchange.getResponseBody();
    if (!headOnly) {
      body.write(response.body());
    }
    body.flush();
  }

  /**
   * Drops what the caller still sends, for at most the discard's time and bytes, so it reads the
   * answer rather than a reset; whether the body ended within them.
   */
  private boolean drop(HttpExchange exchange) {
    long end = System.nanoTime() + limits.discard().toNanos();
    byte[] sink = new byte[16 * 1024];
    long total = 0;
    try {
      InputStream in = exchange.getRequestBody();
      while (total < limits.discardBytes() && System.nanoTime() - end < 0) {
        int n = in.read(sink, 0, (int) Math.min(sink.length, limits.discardBytes() - total));
        if (n < 0) {
          return true;
        }
        total += n;
      }
    } catch (IOException | RuntimeException ended) {
      // The caller left, or the host ended the read: the close that follows finds the same.
      return true;
    }
    return false;
  }

  /**
   * Closes the exchange of a caller that still sends. The host's close first reads what is left of
   * the body, up to an amount of its own, which a caller that trickles would stretch far past the
   * discard. A thread whose interrupt status is set closes an {@link
   * java.nio.channels.InterruptibleChannel} by reading from it, and the host reads from one, so with
   * the status set for the length of the close, the close ends the connection at its first read.
   */
  private static void cut(HttpExchange exchange) {
    boolean interrupted = Thread.currentThread().isInterrupted();
    Thread.currentThread().interrupt();
    try {
      exchange.close();
    } finally {
      if (!interrupted) {
        Thread.interrupted();
      }
    }
  }

  /** The request body as the host gives it, read once, as far as the dispatcher's limit and one byte more. */
  private static final class ExchangeBody implements Dispatcher.Body {
    private final InputStream in;
    boolean failed;

    ExchangeBody(InputStream in) {
      this.in = in;
    }

    @Override
    public byte[] read(long limit) throws IOException {
      try {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] piece = new byte[16 * 1024];
        while (true) {
          long room = (limit == Long.MAX_VALUE ? limit : limit + 1) - out.size();
          int n = in.read(piece, 0, (int) Math.min(piece.length, room));
          if (n < 0) {
            return out.toByteArray();
          }
          out.write(piece, 0, n);
          if (out.size() > limit) {
            return null;
          }
        }
      } catch (IOException | RuntimeException e) {
        failed = true;
        throw e;
      }
    }
  }
}
