package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.sun.net.httpserver.HttpServer;
import fixtures.conformance.Conformance;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * The mount's lifecycle and the ownership it shares with the listener ({@code wire/startup-v2.md}
 * §8, §10): a mount owns its interfaces from mounting until it is closed; two owners of one
 * interface (two mounts, or a mount and a listener) keep a plain client's calls in this process
 * until the last of them stops, and then the calls go where the settings say.
 */
class MountLifecycleTest {
  private static final HttpClient HTTP = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).build();

  private static int closedPort() throws Exception {
    try (ServerSocket s = new ServerSocket(0)) {
      return s.getLocalPort();
    }
  }

  /** A runtime that provides Conformance, and whose plain client of it goes to a closed port when not served here. */
  private static Caravan runtime(String peer) {
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_AUTH", "none", "CARAVAN_RPC_PEER_CONFORMANCE", peer));
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
    return rpc;
  }

  /** Where the plain client's call went: "local", or the transport error's text. */
  private static String plainCall(Caravan rpc) throws Exception {
    try {
      rpc.client(Conformance.WAGON).ping(CallContext.background().withTimeout(Duration.ofSeconds(5)), Conformance.PingArgs.of()).get(10, TimeUnit.SECONDS);
      return "local";
    } catch (ExecutionException e) {
      return String.valueOf(e.getCause());
    }
  }

  private static int health(int port) throws Exception {
    return HTTP.send(HttpRequest.newBuilder(URI.create("http://127.0.0.1:" + port + "/_caravan/health")).GET().build(), HttpResponse.BodyHandlers.discarding())
        .statusCode();
  }

  private static int ping(int port) throws Exception {
    return HTTP.send(HttpRequest.newBuilder(URI.create("http://127.0.0.1:" + port + "/_caravan/rpc/Conformance/ping")).header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2").header("X-Caravan-Rpc-Interface", Conformance.WAGON.identity()).POST(HttpRequest.BodyPublishers.ofString("{\"args\":{}}"))
        .build(), HttpResponse.BodyHandlers.discarding()).statusCode();
  }

  @Test
  void twoMountsOwnTheInterfaceUntilTheLastIsClosed() throws Exception {
    String peer = "http://127.0.0.1:" + closedPort();
    Caravan rpc = runtime(peer);
    Mounted first = rpc.mount(Conformance.WAGON);
    Mounted second = rpc.mount(Conformance.WAGON);
    HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
    server.createContext(Mounted.CONTEXT, first);
    server.start();
    try {
      int port = server.getAddress().getPort();
      assertTrue(first.ready());
      assertEquals(200, health(port));
      assertEquals(200, ping(port));
      assertEquals("local", plainCall(rpc));
      first.close();
      assertEquals(503, health(port), "a closed mount drains for good");
      assertEquals("local", plainCall(rpc), "the second mount still owns it");
      second.close();
      String after = plainCall(rpc);
      assertTrue(after.startsWith("caravan.rpc.RpcTransportError") && after.contains(peer), "after the last close the call goes to the peer: " + after);
      second.close();
      assertFalse(second.ready());
    } finally {
      server.stop(0);
    }
  }

  @Test
  void aMountAndAListenerShareTheOwnership() throws Exception {
    String peer = "http://127.0.0.1:" + closedPort();
    Caravan rpc = runtime(peer);
    ServingHandle listener = rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(0).withHostManagedSignals());
    Mounted mount = rpc.mount(Conformance.WAGON);
    assertEquals(200, health(listener.port()));
    mount.close();
    assertEquals("local", plainCall(rpc), "the listener still owns it");
    listener.drain().get(10, TimeUnit.SECONDS);
    String after = plainCall(rpc);
    assertTrue(after.startsWith("caravan.rpc.RpcTransportError") && after.contains(peer), "after the listener drained: " + after);
    // And the other way round: the mount outlives the listener.
    ServingHandle again = rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(0).withHostManagedSignals());
    Mounted kept = rpc.mount(Conformance.WAGON);
    again.close();
    again.closed().get(10, TimeUnit.SECONDS);
    assertEquals("local", plainCall(rpc), "the mount still owns it");
    kept.close();
    assertTrue(plainCall(rpc).contains(peer));
  }

  @Test
  void theHostsDrainRequestComesAndGoes() throws Exception {
    Caravan rpc = runtime("http://127.0.0.1:" + closedPort());
    Mounted mount = rpc.mount(Conformance.WAGON);
    HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
    server.createContext(Mounted.CONTEXT, mount);
    server.start();
    try {
      int port = server.getAddress().getPort();
      mount.drain().get(10, TimeUnit.SECONDS);
      assertTrue(mount.draining());
      assertEquals(503, health(port));
      assertEquals(503, ping(port));
      assertEquals("local", plainCall(rpc), "a drain request is not a close: the mount still owns it");
      mount.resume();
      assertEquals(200, health(port));
      mount.close();
      mount.resume();
      assertEquals(503, health(port), "a closed mount stays closed");
    } finally {
      server.stop(0);
    }
  }

  @Test
  void aMountsRefusalIsThrownNeverAnExit() {
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_AUTH", "none"));
    StartupRefusal refusal = assertThrows(StartupRefusal.class, () -> rpc.mount(Conformance.WAGON));
    assertEquals("caravan-rpc: refused: no-provider: Conformance", refusal.line());
  }
}
