package mount;

import billing.Billing;
import caravan.rpc.Caravan;
import caravan.rpc.Mounted;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import ledger.LedgerBilling;

/** The Billing service inside an HTTP server that has routes of its own. The server, its port and its shutdown are the application's. */
public final class Main {
  private Main() {}

  public static void main(String[] args) throws IOException {
    Caravan rpc = Caravan.create();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    Mounted routes = rpc.mount(Billing.WAGON);
    HttpServer server = HttpServer.create(new InetSocketAddress(Integer.parseInt(System.getenv().getOrDefault("PORT", "8080"))), 0);
    server.setExecutor(Executors.newCachedThreadPool());
    server.createContext(Mounted.CONTEXT, routes);
    server.createContext("/", Main::own);
    server.start();
    // Added last, so a start that fails keeps its own exit status.
    Runtime.getRuntime().addShutdownHook(new Thread(() -> stop(routes, server)));
  }

  private static void own(HttpExchange exchange) throws IOException {
    boolean known = exchange.getRequestURI().getPath().equals("/about");
    byte[] body = (known ? "the Billing service\n" : "no such route\n").getBytes(StandardCharsets.UTF_8);
    exchange.getResponseHeaders().set("Content-Type", "text/plain");
    exchange.sendResponseHeaders(known ? 200 : 404, body.length);
    exchange.getResponseBody().write(body);
    exchange.close();
  }

  /**
   * Refuses new calls, answers those that have begun, and ends. A JVM stopped by a signal exits with 128 and the signal's
   * number, whatever its shutdown hooks do; only {@code halt} gives another status, here 0 for a drain that finished.
   */
  private static void stop(Mounted routes, HttpServer server) {
    int status = 1;
    try {
      routes.drain().get(10, TimeUnit.SECONDS);
      server.stop(0);
      status = 0;
    } catch (Exception failure) {
      failure.printStackTrace();
    } finally {
      Runtime.getRuntime().halt(status);
    }
  }
}
