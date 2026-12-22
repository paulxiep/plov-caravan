package caravan.rpc;

import caravan.rpc.internal.server.Mount;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
import java.io.IOException;
import java.util.concurrent.CompletableFuture;

/**
 * The wire's routes in a {@code com.sun.net.httpserver.HttpServer} the application owns ({@code
 * wire/startup-v2.md} §10). Register it with a trailing slash:
 *
 * <pre>{@code
 * Mounted routes = rpc.mount(Billing.WAGON);
 * server.createContext(Mounted.CONTEXT, routes);
 * }</pre>
 *
 * <p>The application owns the port, its executor, its timeouts and its shutdown; the SDK installs no
 * signal handler, reads no listen setting and sets no JVM-wide server property. The routes are
 * ready once mounted. The JDK's server has no lifespan protocol, so the mount itself is the one
 * owner of its interfaces (they are this process's own, §8) from mounting until {@link #close()};
 * two mounts, or a mount and a listener, of one interface keep it this process's own until the last
 * of them stops.
 *
 * <p><b>A refused caller's body.</b> A request refused before its body is read (a wrong credential,
 * an unknown method, a drain) is answered at once, and what the caller still sends is then dropped,
 * for at most 2 s or 16 MiB, before the connection is closed. The JDK's server owns the connection,
 * so the close at 2 s is an attempt: when the caller announced a body and sends nothing, the
 * server's read is blocked, and the connection and the server's thread stay until the caller sends
 * or leaves, or until a limit of the server's own ends the read. The application arranges for that:
 * give the server an executor with threads to spare, and, if such callers are to be cut off, start
 * the JVM with {@code -Dsun.net.httpserver.maxReqTime=<seconds>}. That limit is in whole seconds, is
 * read once for the whole JVM, and bounds the time any request takes to arrive, so it also cuts the
 * application's own slow uploads. The SDK never sets it. No such caller holds a drain, since it has its
 * answer; a call that was let in and whose body does not arrive has none, and holds it until the same
 * limit, or the caller, ends it.
 */
public final class Mounted implements HttpHandler {
  /** The context to register the routes at: {@code /_caravan/}. */
  public static final String CONTEXT = Mount.CONTEXT;

  private final Mount mount;

  Mounted(Mount mount) {
    this.mount = mount;
  }

  /** Whether calls are served now: not draining and not closed. */
  public boolean ready() {
    return mount.ready();
  }

  /** Whether the routes drain: health and new authenticated calls answer {@code 503}. */
  public boolean draining() {
    return mount.draining();
  }

  /**
   * Sets the host's drain request: from now on health and new authenticated calls answer {@code 503},
   * until {@link #resume()}. No connection is closed: they are the application's.
   *
   * @return a future that completes when every call admitted before this drain has been answered, its
   *     answer written, or has failed. Calls admitted later, after a {@link #resume()}, do not hold
   *     it, and overlapping drains complete independently, each on a thread of its own
   */
  public CompletableFuture<Void> drain() {
    return mount.drain();
  }

  /** Takes back the host's drain request; a closed mount stays closed. The future of a drain already asked for still completes. */
  public void resume() {
    mount.resume();
  }

  /** Drains for good and gives up the mount's ownership of its interfaces, once. */
  public void close() {
    mount.close();
  }

  @Override
  public void handle(HttpExchange exchange) throws IOException {
    mount.handle(exchange);
  }
}
