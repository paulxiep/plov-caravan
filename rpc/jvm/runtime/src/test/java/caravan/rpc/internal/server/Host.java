package caravan.rpc.internal.server;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * An application's own {@code HttpServer} on loopback with a route of its own, {@code /about}, and
 * the mount at {@link Mount#CONTEXT}: the host's defaults, no system property set.
 */
final class Host implements AutoCloseable {
  final HttpServer server;
  final Mount mount;
  private final ExecutorService executor;

  Host(Fixture fixture) throws IOException {
    server = HttpServer.create(Fixture.LOOPBACK, 0);
    executor = Executors.newFixedThreadPool(16, r -> {
      Thread t = new Thread(r, "host-worker");
      t.setDaemon(true);
      return t;
    });
    server.setExecutor(executor);
    server.createContext("/about", exchange -> {
      byte[] body = "about".getBytes(StandardCharsets.UTF_8);
      exchange.sendResponseHeaders(200, body.length);
      try (OutputStream out = exchange.getResponseBody()) {
        out.write(body);
      }
    });
    mount = Mount.open(fixture.options(), MountLimits.defaults(), fixture.ownership());
    server.createContext(Mount.CONTEXT, mount);
    server.start();
  }

  int port() {
    return server.getAddress().getPort();
  }

  @Override
  public void close() {
    server.stop(0);
    executor.shutdownNow();
    mount.close();
  }
}
