package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import fixtures.conformance.Conformance;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.function.Supplier;

/** A child process that serves {@code Conformance}, seen from outside: its settings, and what health and calls answer. */
final class ChildServer {
  static final String TOKEN = "secret-token";
  static final HttpClient HTTP = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).connectTimeout(Duration.ofSeconds(5)).build();

  private ChildServer() {}

  static int freePort() throws IOException {
    try (ServerSocket s = new ServerSocket()) {
      s.setReuseAddress(true);
      s.bind(new InetSocketAddress("127.0.0.1", 0));
      return s.getLocalPort();
    }
  }

  static Map<String, String> settings(String... pairs) {
    Map<String, String> out = new LinkedHashMap<>();
    for (int i = 0; i < pairs.length; i += 2) {
      out.put(pairs[i], pairs[i + 1]);
    }
    return out;
  }

  /** A role that serves Conformance on a free port, with its credential. */
  static Map<String, String> serving(String role, int port) {
    Map<String, String> s = settings("CARAVAN_RPC_ROLE", role + "Conformance", "CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN);
    if (role.equals("main+serve:")) {
      s.put("CARAVAN_RPC_BIND_ADDR", "127.0.0.1:" + port);
    } else {
      s.put("PORT", Integer.toString(port));
    }
    return s;
  }

  static int health(int port) {
    try {
      return HTTP.send(HttpRequest.newBuilder(URI.create("http://127.0.0.1:" + port + "/_caravan/health")).timeout(Duration.ofSeconds(5)).GET().build(),
          HttpResponse.BodyHandlers.discarding()).statusCode();
    } catch (IOException e) {
      return -1;
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      return -1;
    }
  }

  static HttpRequest call(int port, String method, String body, String token) {
    HttpRequest.Builder b = HttpRequest.newBuilder(URI.create("http://127.0.0.1:" + port + "/_caravan/rpc/Conformance/" + method)).timeout(Duration.ofSeconds(30))
        .header("Content-Type", "application/json").header("X-Caravan-Rpc-Version", "2").header("X-Caravan-Rpc-Interface", Conformance.WAGON.identity())
        .POST(HttpRequest.BodyPublishers.ofString(body));
    if (token != null) {
      b.header("Authorization", "Bearer " + token);
    }
    return b.build();
  }

  static int ping(int port, String token) {
    try {
      return HTTP.send(call(port, "ping", "{\"args\":{}}", token), HttpResponse.BodyHandlers.discarding()).statusCode();
    } catch (IOException e) {
      return -1;
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      return -1;
    }
  }

  static CompletableFuture<HttpResponse<String>> held(int port) {
    return HTTP.sendAsync(call(port, "async_echo", "{\"args\":{\"text\":\"held\"}}", TOKEN), HttpResponse.BodyHandlers.ofString());
  }

  /** Polls {@code observe} until it gives {@code expected}, for at most 10 s; returns the last value seen. */
  static int poll(Supplier<Integer> observe, int expected) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    int seen = observe.get();
    while (seen != expected && System.nanoTime() < until) {
      Thread.sleep(20);
      seen = observe.get();
    }
    return seen;
  }

  static int port(ChildJvm child) throws InterruptedException {
    String line = child.await(l -> l.startsWith("{\"event\":\"listening\""), 30);
    return Integer.parseInt(line.replaceAll(".*\"port\":(\\d+).*", "$1"));
  }

  /** Started, bound, released and ready. */
  static int ready(ChildJvm child) throws Exception {
    int port = port(child);
    child.send("release-ready");
    assertEquals(200, poll(() -> health(port), 200), "never ready: " + child.out + child.err);
    return port;
  }

  static void noRefusalLine(ChildJvm child) {
    assertTrue(child.err.stream().noneMatch(l -> l.startsWith("caravan-rpc: refused:")), "a refusal line: " + child.err);
  }
}
