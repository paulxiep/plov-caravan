package caravan.rpc.internal.http;

import java.net.InetAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/** What every scenario shares in one JVM: the state's name, the TLS material, call ids and the attempt counts. */
final class Env {
  static final byte[] SMALL = "{\"args\":{}}".getBytes(StandardCharsets.UTF_8);
  static final byte[] BIG = new byte[8 << 20];

  final String state;
  final TestTls tls;
  final HttpTransport auto = new HttpTransport(HttpTransport.Settings.defaults());
  private final AtomicLong ids = new AtomicLong(1000);
  private final Map<Long, AtomicInteger> attempts = new ConcurrentHashMap<>();

  Env(String state) throws Exception {
    this.state = state;
    this.tls = TestTls.make();
  }

  long next() {
    return ids.incrementAndGet();
  }

  /** The attempt observer for call {@code id}: it counts under that id. */
  AttemptObserver observer(long id) {
    return address -> attempts.computeIfAbsent(id, k -> new AtomicInteger()).incrementAndGet();
  }

  int attempts(long id) {
    AtomicInteger n = attempts.get(id);
    return n == null ? 0 : n.get();
  }

  /** A Wire 2 request for call {@code id}, counted by its observer, with a deadline {@code ms} after {@code start}. */
  Request request(URI peer, long id, byte[] body, long start, long ms) {
    return new Request(
        peer,
        "/_caravan/rpc/Billing/charge",
        List.of(
            new HttpField(FaultPeer.CALL_ID, Long.toString(id)),
            new HttpField("Content-Type", "application/json"),
            new HttpField("X-Caravan-Rpc-Version", "2"),
            new HttpField("X-Caravan-Rpc-Interface", "Billing@2.0.0")),
        body,
        start + TimeUnit.MILLISECONDS.toNanos(ms),
        observer(id));
  }

  /**
   * A resolver for tests: {@code fail.test} has no address, {@code slow.test} answers loopback
   * after 800 ms, and anything else goes to the JDK's resolver.
   */
  static final class TestResolver implements NameResolver {
    static final long SLOW_MS = 800;
    private volatile long returnedAt;

    @Override
    public InetAddress resolve(String host) throws UnknownHostException {
      if (host.equals("fail.test")) {
        throw new UnknownHostException(host + " (the test resolver has no address for it)");
      }
      if (host.equals("slow.test")) {
        try {
          Thread.sleep(SLOW_MS);
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
        returnedAt = System.nanoTime();
        return InetAddress.getByName("127.0.0.1");
      }
      return NameResolver.JDK.resolve(host);
    }

    long returnedAt() {
      return returnedAt;
    }
  }
}
