package caravan.rpc;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpTransport;
import caravan.rpc.internal.http.NameResolver;
import caravan.rpc.internal.http.OutcomeListener;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.Transport;
import fixtures.conformance.Conformance;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.ServerSocket;
import java.net.SocketAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * The three counts of each call through the public API, in a JVM of its own: {@code CountsMain
 * clean} or {@code CountsMain hostile}. For each scenario, the attempt observer's calls, the
 * connections the peer accepted and the request lines it read must equal what the scenario states,
 * none may be above one, and the caller must see the outcome the scenario states. A control, one
 * call over a transport that sends it twice on purpose, must count 1,2,2 and fail that check.
 *
 * <p>{@code hostile} expects a JVM started with {@link #OPTIONS} (the JDK's HTTP retry, keep-alive,
 * redirect and proxy properties): both JDK clients send a {@code POST} while they are in force, the
 * all-method retry property is then cleared (the JDK has read it already), and the JVM's proxy
 * selector is replaced by one that sends everything to a SOCKS proxy on a dead port.
 */
final class CountsMain {
  static final List<String> OPTIONS = List.of("-Djdk.httpclient.enableAllMethodRetry=true", "-Dsun.net.http.retryPost=true", "-Dhttp.keepAlive=true",
      "-Dhttp.maxConnections=100", "-Djdk.httpclient.redirects.retrylimit=20", "-Dhttp.maxRedirects=50", "-Dhttp.proxyHost=127.0.0.1", "-Dhttp.proxyPort=9",
      "-Dhttps.proxyHost=127.0.0.1", "-Dhttps.proxyPort=9");
  static final List<String> RETRY_KEYS = List.of("jdk.httpclient.enableAllMethodRetry", "sun.net.http.retryPost", "http.keepAlive",
      "jdk.httpclient.redirects.retrylimit", "http.maxRedirects");

  private static final String TOKEN = WireVectors.SHARED_TOKEN;
  private static final long SLOW_LOOKUP_MS = 800;

  private CountsMain() {}

  /** The three counts. */
  record Counts(int attempts, int connections, int requestLines) {
    @Override
    public String toString() {
      return attempts + "," + connections + "," + requestLines;
    }
  }

  /** Whether {@code seen} is what a scenario states: equal, and no count above one. */
  static boolean check(Counts seen, Counts expected) {
    return seen.equals(expected) && seen.attempts() <= 1 && seen.connections() <= 1 && seen.requestLines() <= 1;
  }

  /** A resolver for the tests: {@code fail.test} has no address, {@code slow.test} answers loopback late; any other name the JDK's. */
  static final class TestResolver implements NameResolver {
    @Override
    public InetAddress resolve(String host) throws UnknownHostException {
      if (host.equals("fail.test")) {
        throw new UnknownHostException(host);
      }
      if (host.equals("slow.test")) {
        try {
          Thread.sleep(SLOW_LOOKUP_MS);
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
        return InetAddress.getByName("127.0.0.1");
      }
      return NameResolver.JDK.resolve(host);
    }
  }

  private static Dispatcher provider() {
    return WireVectorsTest.peer(Caravan.inProcess(), new ConformanceProvider(null), new CopyOnWriteArrayList<>());
  }

  private interface Scenario {
    String run(AtomicInteger attempts, WirePeer peer) throws Exception;
  }

  private static ClientOptions options(String url, AtomicInteger attempts) {
    return ClientOptions.defaults().withUrl(url).withToken(TOKEN).withAttemptObserver(address -> attempts.incrementAndGet());
  }

  private static String outcome(CompletableFuture<?> call) {
    try {
      return "ok " + call.get(10, TimeUnit.SECONDS);
    } catch (java.util.concurrent.ExecutionException e) {
      Throwable failure = RpcError.unwrap(e);
      String extra = failure instanceof RpcTransportError ? " status=" + ((RpcTransportError) failure).status() + " written="
          + ((RpcTransportError) failure).requestWritten() + " timedOut=" + ((RpcTransportError) failure).timedOut()
          : failure instanceof RpcContractError ? " status=" + ((RpcContractError) failure).status() + " code=" + ((RpcContractError) failure).code() : "";
      return failure.getClass().getSimpleName() + extra;
    } catch (java.util.concurrent.CancellationException e) {
      return "cancelled";
    } catch (InterruptedException | java.util.concurrent.TimeoutException e) {
      return "no outcome: " + e;
    }
  }

  private static Caravan withResolver() {
    return Caravan.create(Map.of(), new HttpTransport(HttpTransport.Settings.defaults().withResolver(new TestResolver())));
  }

  public static void main(String[] args) throws Exception {
    String state = args.length > 0 ? args[0] : "clean";
    if (state.equals("clean")) {
      for (String key : RETRY_KEYS) {
        if (System.getProperty(key) != null) {
          throw new IllegalStateException(key + " is set: this is not a clean JVM");
        }
      }
      System.out.println("STATE clean jdk=" + System.getProperty("java.runtime.version"));
    } else {
      String warm = warm();
      String cleared = System.clearProperty("jdk.httpclient.enableAllMethodRetry");
      ProxySelector.setDefault(new DeadSocks());
      System.out.println("STATE hostile jdk=" + System.getProperty("java.runtime.version") + " " + warm + " cleared=" + cleared + " retryPost="
          + System.getProperty("sun.net.http.retryPost") + " proxyHost=" + System.getProperty("http.proxyHost") + " selector=dead-socks");
    }
    Map<String, Object[]> scenarios = new java.util.LinkedHashMap<>();
    scenarios.put("local-call", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> {
      Caravan rpc = Caravan.create(Map.of());
      rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
      return outcome(rpc.client(Conformance.WAGON, ClientOptions.defaults().withAttemptObserver(a -> attempts.incrementAndGet())).ping(CallContext.background(),
          Conformance.PingArgs.of()));
    }});
    scenarios.put("refused-before-io-bad-argument", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> outcome(Caravan.create(Map.of())
        .client(Conformance.WAGON, options("http://127.0.0.1:" + peer.port(), attempts))
        .echoScalars(CallContext.background(), Conformance.EchoScalarsArgs.of("s", 1, Double.NaN, true, null)))});
    scenarios.put("refused-before-io-function-callee", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> outcome(Caravan.create(Map.of(
        "CARAVAN_RPC_PEERS", "{\"Conformance\":{\"mode\":\"function\",\"url\":\"http://127.0.0.1:" + peer.port() + "/\"}}"))
        .client(Conformance.WAGON, ClientOptions.defaults().withAttemptObserver(a -> attempts.incrementAndGet())).ping(CallContext.background(),
            Conformance.PingArgs.of()))});
    scenarios.put("lookup-failed", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> outcome(withResolver()
        .client(Conformance.WAGON, options("http://fail.test:" + peer.port(), attempts)).ping(CallContext.background(), Conformance.PingArgs.of()))});
    scenarios.put("lookup-after-deadline", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> {
      String said = outcome(withResolver().client(Conformance.WAGON, options("http://slow.test:" + peer.port(), attempts).withTimeout(Duration.ofMillis(300)))
          .ping(CallContext.background(), Conformance.PingArgs.of()));
      Thread.sleep(SLOW_LOOKUP_MS + 400);
      return said;
    }});
    scenarios.put("lookup-after-cancel", new Object[] {new Counts(0, 0, 0), (Scenario) (attempts, peer) -> {
      CompletableFuture<Void> call = withResolver().client(Conformance.WAGON, options("http://slow.test:" + peer.port(), attempts))
          .ping(CallContext.background(), Conformance.PingArgs.of());
      Thread.sleep(100);
      call.cancel(true);
      Thread.sleep(SLOW_LOOKUP_MS + 400);
      return outcome(call);
    }});
    scenarios.put("connection-refused", new Object[] {new Counts(1, 0, 0), (Scenario) (attempts, peer) -> {
      int closed;
      try (ServerSocket stopped = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
        closed = stopped.getLocalPort();
      }
      return outcome(Caravan.create(Map.of()).client(Conformance.WAGON, options("http://127.0.0.1:" + closed, attempts))
          .ping(CallContext.background(), Conformance.PingArgs.of()));
    }});
    scenarios.put("tls-validation-failed", new Object[] {new Counts(1, 1, 0), null});
    scenarios.put("delivered-post", new Object[] {new Counts(1, 1, 1), (Scenario) (attempts, peer) -> outcome(Caravan.create(Map.of())
        .client(Conformance.WAGON, options("http://127.0.0.1:" + peer.port(), attempts)).asyncEcho(CallContext.background(),
            Conformance.AsyncEchoArgs.of("delivered")))});
    scenarios.put("dropped-reply", new Object[] {new Counts(1, 1, 1), null});

    // What each scenario's caller must see, beside its counts.
    Map<String, String> outcomes = new java.util.HashMap<>();
    outcomes.put("local-call", "ok null");
    outcomes.put("refused-before-io-bad-argument", "RpcContractError status=0 code=bad-argument");
    outcomes.put("refused-before-io-function-callee", "RpcContractError status=0 code=function-unsupported");
    outcomes.put("lookup-failed", "RpcTransportError status=0 written=false timedOut=false");
    outcomes.put("lookup-after-deadline", "RpcTransportError status=0 written=false timedOut=true");
    outcomes.put("lookup-after-cancel", "cancelled");
    outcomes.put("connection-refused", "RpcTransportError status=0 written=false timedOut=false");
    outcomes.put("tls-validation-failed", "RpcTransportError status=0 written=false timedOut=false");
    outcomes.put("delivered-post", "ok delivered");
    outcomes.put("dropped-reply", "RpcTransportError status=0 written=true timedOut=false");

    int failed = 0;
    for (Map.Entry<String, Object[]> entry : scenarios.entrySet()) {
      String name = entry.getKey();
      Counts expected = (Counts) entry.getValue()[0];
      AtomicInteger attempts = new AtomicInteger();
      String said;
      Counts seen;
      try (WirePeer peer = name.equals("tls-validation-failed") ? WirePeer.untrustedTls() : WirePeer.plain(name.equals("dropped-reply") ? null : provider())) {
        Scenario scenario = (Scenario) entry.getValue()[1];
        if (name.equals("tls-validation-failed")) {
          said = outcome(Caravan.create(Map.of()).client(Conformance.WAGON, options("https://127.0.0.1:" + peer.port(), attempts))
              .ping(CallContext.background(), Conformance.PingArgs.of()));
        } else if (name.equals("dropped-reply")) {
          said = outcome(Caravan.create(Map.of()).client(Conformance.WAGON, options("http://127.0.0.1:" + peer.port(), attempts))
              .ping(CallContext.background(), Conformance.PingArgs.of()));
        } else {
          said = scenario.run(attempts, peer);
        }
        Thread.sleep(200);
        seen = new Counts(attempts.get(), peer.accepted.get(), peer.requestLines.get());
      } catch (Exception e) {
        said = "threw " + e;
        seen = new Counts(-1, -1, -1);
      }
      String expectedOutcome = outcomes.get(name);
      boolean pass = check(seen, expected) && said.equals(expectedOutcome);
      failed += pass ? 0 : 1;
      System.out.println("COUNT state=" + state + " jdk=" + Runtime.version().feature() + " scenario=" + name + " counts=" + seen + " expected=" + expected + " "
          + (pass ? "PASS" : "FAIL") + " outcome=" + said + " expectedOutcome=" + expectedOutcome);
    }
    // The control: ONE call through the public API over a transport broken on purpose, which sends
    // the request a second time where the attempt observer does not see it, as a hidden retry
    // would. It must count 1,2,2, and the check must fail it.
    try (WirePeer peer = WirePeer.plain(provider())) {
      AtomicInteger attempts = new AtomicInteger();
      SendsTwice broken = new SendsTwice(new HttpTransport(HttpTransport.Settings.defaults()));
      String said = outcome(Caravan.create(Map.of(), broken).client(Conformance.WAGON, options("http://127.0.0.1:" + peer.port(), attempts))
          .ping(CallContext.background(), Conformance.PingArgs.of()));
      broken.second.await(10, TimeUnit.SECONDS);
      Thread.sleep(200);
      Counts seen = new Counts(attempts.get(), peer.accepted.get(), peer.requestLines.get());
      boolean caught = seen.equals(new Counts(1, 2, 2)) && !check(seen, new Counts(1, 1, 1)) && said.equals("ok null");
      failed += caught ? 0 : 1;
      System.out.println("COUNT state=" + state + " jdk=" + Runtime.version().feature() + " scenario=control-one-call-sent-twice counts=" + seen
          + " expected=1,1,1 " + (caught ? "PASS (the double send counted 1,2,2 and the check failed it)" : "FAIL (the control did not count 1,2,2, or the check"
              + " passed it)") + " outcome=" + said);
    }
    System.out.println("SUMMARY state=" + state + " jdk=" + Runtime.version().feature() + " scenarios=" + (scenarios.size() + 1) + " failed=" + failed);
    System.out.flush();
    System.exit(failed == 0 ? 0 : 1);
  }

  /**
   * A transport double broken on purpose: each exchange is started once as asked and once more
   * with no attempt observer; the caller gets the first exchange and its outcome only.
   */
  static final class SendsTwice implements Transport {
    private final Transport inner;
    final CountDownLatch second = new CountDownLatch(1);

    SendsTwice(Transport inner) {
      this.inner = inner;
    }

    @Override
    public Exchange start(Request request, OutcomeListener listener) {
      Exchange first = inner.start(request, listener);
      Request again = new Request(request.peer(), request.path(), request.headers(), request.body(), request.deadlineNanos(), null);
      inner.start(again, outcome -> second.countDown());
      return first;
    }
  }

  /** One POST from each JDK client while the retry properties are in force. */
  private static String warm() throws Exception {
    try (WirePeer peer = WirePeer.plain(provider())) {
      URI uri = URI.create("http://127.0.0.1:" + peer.port() + "/_caravan/health");
      HttpClient client = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).build();
      HttpResponse<String> first = client.send(HttpRequest.newBuilder(uri).POST(HttpRequest.BodyPublishers.ofString("{}")).build(),
          HttpResponse.BodyHandlers.ofString());
      HttpURLConnection second = (HttpURLConnection) uri.toURL().openConnection();
      second.setRequestMethod("POST");
      second.setDoOutput(true);
      try (OutputStream out = second.getOutputStream()) {
        out.write("{}".getBytes(StandardCharsets.UTF_8));
      }
      int status = second.getResponseCode();
      try (InputStream in = second.getErrorStream() != null ? second.getErrorStream() : second.getInputStream()) {
        in.readAllBytes();
      }
      return "warm=HttpClient:" + first.statusCode() + ",HttpURLConnection:" + status;
    }
  }

  /** A proxy selector that sends everything to a SOCKS proxy on a port where nothing listens. */
  static final class DeadSocks extends ProxySelector {
    private final int port;

    DeadSocks() throws IOException {
      try (ServerSocket socket = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
        port = socket.getLocalPort();
      }
    }

    @Override
    public List<Proxy> select(URI uri) {
      return new ArrayList<>(List.of(new Proxy(Proxy.Type.SOCKS, new InetSocketAddress("127.0.0.1", port))));
    }

    @Override
    public void connectFailed(URI uri, SocketAddress address, IOException failure) {}
  }
}
