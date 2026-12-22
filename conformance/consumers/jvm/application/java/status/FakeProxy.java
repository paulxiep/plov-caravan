package status;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;

/**
 * An HTTP server on the loopback address that answers every request itself, with one status and the body of a
 * well-formed error envelope, as a gateway in front of a provider might. {@code X-Caravan-Rpc-Version} is what tells a
 * provider's answer from it; the proxy sends it only when told to, which shows that the envelope is one a caller reads.
 */
final class FakeProxy implements AutoCloseable {
  private static final byte[] ENVELOPE =
      "{\"ok\":false,\"error\":{\"code\":\"CardDeclined\",\"message\":\"the card was declined\",\"details\":{\"reason\":\"a proxy says so\"}}}".getBytes(StandardCharsets.UTF_8);

  private final HttpServer server;

  FakeProxy(int status, boolean versionHeader) throws IOException {
    server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
    server.createContext("/", exchange -> {
      exchange.getRequestBody().readAllBytes();
      exchange.getResponseHeaders().set("Content-Type", "application/json");
      if (versionHeader) {
        exchange.getResponseHeaders().set("X-Caravan-Rpc-Version", "2");
      }
      exchange.sendResponseHeaders(status, ENVELOPE.length);
      exchange.getResponseBody().write(ENVELOPE);
      exchange.close();
    });
    server.start();
  }

  String url() {
    return "http://127.0.0.1:" + server.getAddress().getPort();
  }

  @Override
  public void close() {
    server.stop(0);
  }
}
