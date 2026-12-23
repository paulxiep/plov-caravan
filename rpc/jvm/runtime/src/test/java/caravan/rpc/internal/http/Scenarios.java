package caravan.rpc.internal.http;

import java.io.EOFException;
import java.io.IOException;
import java.net.ConnectException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import javax.net.ssl.SSLException;

/**
 * Every transport scenario, run once in the test JVM (a clean one: no HTTP property set) and once
 * in a child JVM started with the JDK's HTTP retry properties and its HTTP clients warmed first.
 * Each returns a line of measurements, or throws {@link AssertionError}.
 *
 * <p>The gate's three counts are, for each call: the attempt observer's calls, the connections the
 * fault peer accepted, and the request lines it read. A deadline is on time when its outcome is
 * observed (the listener running) in {@code [d, d + 200 ms]} on the monotonic clock.
 */
final class Scenarios {
  /** How late an outcome due at a deadline may be observed. */
  static final long TOLERANCE_MS = 200;

  static final String OK = "{\"ok\":true,\"result\":null}";
  static final String UNAUTHENTICATED = "{\"ok\":false,\"error\":{\"code\":\"unauthenticated\",\"message\":\"no\"}}";

  private Scenarios() {}

  /** One scenario: a name and a body. */
  interface Body {
    String run(Env env) throws Exception;
  }

  record Scenario(String name, Body body) {}

  /** One result line, the same in both JVM states: {@code RESULT state=… jdk=… io=… <name> PASS|FAIL <detail>}. */
  static String line(Env env, String name, boolean pass, String detail) {
    return "RESULT state=" + env.state + " jdk=" + Runtime.version().feature() + " io=" + (env.auto.usesVirtualThreads() ? "virtual" : "platform")
        + " " + name + " " + (pass ? "PASS" : "FAIL") + " " + detail.replace('\n', ' ');
  }

  static List<Scenario> all() {
    return List.of(
        // the gate's counts, at transport level
        new Scenario("count.refused-before-io", Scenarios::countRefusedBeforeIo),
        new Scenario("count.lookup-failed-jdk-resolver", Scenarios::countLookupFailedJdk),
        new Scenario("count.lookup-failed", Scenarios::countLookupFailed),
        new Scenario("count.lookup-after-deadline", Scenarios::countLookupLate),
        new Scenario("count.lookup-after-abort", Scenarios::countLookupAborted),
        new Scenario("count.refused-connection", Scenarios::countRefusedConnection),
        new Scenario("count.tls-untrusted-certificate", Scenarios::countTlsUntrusted),
        new Scenario("count.tls-wrong-host-name", Scenarios::countTlsWrongName),
        new Scenario("count.delivered", Scenarios::countDelivered),
        new Scenario("count.reply-dropped", Scenarios::countReplyDropped),
        new Scenario("count.many-calls", Scenarios::countMany),
        new Scenario("count.control-sent-twice", Scenarios::countControlSentTwice),
        // the deadline over the whole transfer
        new Scenario("deadline.no-head", env -> deadlineStalled(env, -1)),
        new Scenario("deadline.head-200-body-stalled", env -> deadlineStalled(env, 200)),
        new Scenario("deadline.head-401-body-stalled", env -> deadlineStalled(env, 401)),
        new Scenario("deadline.blocked-write", Scenarios::deadlineBlockedWrite),
        new Scenario("deadline.twenty-concurrent", Scenarios::deadlineConcurrent),
        new Scenario("deadline.already-past", Scenarios::deadlinePast),
        // abort
        new Scenario("abort.blocked-write", Scenarios::abortBlockedWrite),
        new Scenario("abort.waiting-for-head", Scenarios::abortWaitingForHead),
        new Scenario("abort.after-reply", Scenarios::abortAfterReply),
        // short transfers: status and headers kept, no partial bytes
        new Scenario("short.401-body-cut", env -> shortCut(env, 401, UNAUTHENTICATED)),
        new Scenario("short.200-body-cut", env -> shortCut(env, 200, OK)),
        new Scenario("short.chunked-cut", Scenarios::shortChunked),
        new Scenario("short.reset-in-body", Scenarios::shortReset),
        // replies
        new Scenario("reply.chunked", Scenarios::replyChunked),
        new Scenario("reply.close-delimited", Scenarios::replyCloseDelimited),
        new Scenario("reply.http-1.0", Scenarios::replyHttp10),
        new Scenario("reply.421-not-retried", Scenarios::reply421),
        new Scenario("reply.redirects-not-followed", Scenarios::replyRedirects),
        new Scenario("reply.keep-alive-not-reused", Scenarios::replyKeepAliveIgnored),
        new Scenario("reply.reset-after-request", Scenarios::replyReset),
        new Scenario("early-refusal.4MiB-peer-discards", env -> earlyRefusal(env, true)),
        new Scenario("early-refusal.4MiB-peer-closes", env -> earlyRefusal(env, false)),
        // a listener that blocks holds no other call up
        new Scenario("held.deadline", env -> heldDeadline(env, new long[] {400})),
        new Scenario("held.ten-deadlines", env -> heldDeadline(env, new long[] {300, 350, 400, 450, 500, 550, 600, 650, 700, 750})),
        new Scenario("held.abort", Scenarios::heldAbort),
        new Scenario("held.after-reply", Scenarios::heldAfterReply),
        new Scenario("held.twenty-on-platform-threads", Scenarios::heldManyPlatform),
        new Scenario("held.by-computing-after-deadline", env -> heldByComputing(env, false)),
        new Scenario("held.by-computing-after-reply", env -> heldByComputing(env, true)),
        // TLS
        new Scenario("tls.trusted", Scenarios::tlsTrusted),
        new Scenario("tls.stalled-handshake", Scenarios::tlsStalledHandshake),
        new Scenario("tls.blocked-write-deadline", env -> tlsBlockedWrite(env, false)),
        new Scenario("tls.blocked-write-abort", env -> tlsBlockedWrite(env, true)),
        // heads
        new Scenario("head.over-default-bound", env -> headOverBound(env, HttpTransport.DEFAULT_MAX_HEAD_BYTES)),
        new Scenario("head.over-set-bound", env -> headOverBound(env, 1024)),
        new Scenario("head.interim-1xx", Scenarios::headInterim),
        new Scenario("head.eight-interim", env -> headManyInterim(env, 8)),
        new Scenario("head.nine-interim", env -> headManyInterim(env, 9)),
        new Scenario("head.101-not-asked", Scenarios::head101),
        new Scenario("head.malformed-status", Scenarios::headMalformed),
        new Scenario("body.over-limit", Scenarios::bodyOverLimit),
        // addresses, lookup, proxies
        new Scenario("address.ipv6-literal", Scenarios::ipv6Literal),
        new Scenario("address.jdk-resolver-localhost", Scenarios::jdkResolverLocalhost),
        new Scenario("proxy.selector-never-asked", Scenarios::proxySelectorNeverAsked),
        // the bound on calls in flight on platform threads
        new Scenario("bound.over-the-bound-expires-unattempted", Scenarios::boundQueuedExpires),
        new Scenario("bound.lookup-thread-holds-its-slot", Scenarios::boundLookupHoldsSlot));
  }

  // ------------------------------------------------------------------ peers' scripts

  static final FaultPeer.Script DELIVER =
      c -> {
        if (c.request() != null) {
          c.send(reply(200, "OK", "", OK));
        }
        c.drain(3000);
      };
  static final FaultPeer.Script DROP =
      c -> {
        c.request();
        c.close();
      };
  static final FaultPeer.Script HOLD_AFTER_REQUEST =
      c -> {
        c.request();
        c.drain(15_000);
      };
  static final FaultPeer.Script HOLD_AFTER_FIRST_BYTE = FaultPeer.Conn::holdAfterFirstByte;

  static FaultPeer.Script stallHead(int status) {
    return c -> {
      c.request();
      c.send("HTTP/1.1 " + status + " Stalled\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: 30\r\n\r\n{");
      c.drain(15_000);
    };
  }

  static FaultPeer.Script answer(String response) {
    return c -> {
      c.request();
      c.send(response);
      c.close();
    };
  }

  static String reply(int status, String reason, String extra, String body) {
    return "HTTP/1.1 " + status + " " + reason + "\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: "
        + body.getBytes(StandardCharsets.UTF_8).length + "\r\n" + extra + "\r\n" + body;
  }

  // ------------------------------------------------------------------ checks

  static void check(boolean ok, String what) {
    if (!ok) {
      throw new AssertionError(what);
    }
  }

  static long ms(long from, long to) {
    return TimeUnit.NANOSECONDS.toMillis(to - from);
  }

  /** The outcome came no earlier than the deadline and no later than the tolerance after it; returns how late. */
  static long onTime(String what, long deadline, long at) {
    long late = at - deadline;
    check(late >= 0, what + ": observed " + TimeUnit.NANOSECONDS.toMicros(-late) + " µs before its deadline");
    check(late <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), what + ": observed " + ms(deadline, at) + " ms after its deadline");
    return ms(deadline, at);
  }

  static String counts(Env env, long id, FaultPeer p) {
    return env.attempts(id) + "," + p.accepted() + "," + p.lines(id);
  }

  /** The gate's check: the three counts equal the scenario's, and none is above one. */
  static void expectCounts(String got, String expected) {
    for (String n : got.split(",")) {
      check(Integer.parseInt(n) <= 1, "a count is above one: " + got);
    }
    check(got.equals(expected), "counts " + got + ", expected " + expected);
  }

  static void settle() throws InterruptedException {
    Thread.sleep(200);
  }

  static boolean idleWithin(HttpTransport t, long ms) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(ms);
    while (t.inFlight() != 0 && System.nanoTime() < until) {
      Thread.sleep(2);
    }
    return t.inFlight() == 0;
  }

  static void sleepUntil(long nanos) throws InterruptedException {
    long d;
    while ((d = nanos - System.nanoTime()) > 0) {
      Thread.sleep(Math.max(1, TimeUnit.NANOSECONDS.toMillis(d)));
    }
  }

  static String brief(Outcome o) {
    String s = String.valueOf(o);
    if (o instanceof Outcome.NotSent n) {
      s = "NotSent[" + n.stage() + ", " + n.cause().getClass().getSimpleName() + "]";
    } else if (o instanceof Outcome.Failed f) {
      s = "Failed[" + f.stage() + ", " + f.cause().getClass().getSimpleName() + ": " + f.cause().getMessage() + "]";
    } else if (o instanceof Outcome.ShortReply r) {
      s = "ShortReply[status=" + r.head().status() + ", " + r.cause().getClass().getSimpleName() + "]";
    } else if (o instanceof Outcome.Expired e) {
      s = "Expired[" + e.stage() + (e.head() == null ? "" : ", status=" + e.head().status()) + "]";
    }
    return s.replace(' ', '_');
  }

  static String timerThread() {
    return IoThreads.PREFIX + "timer";
  }

  static HttpTransport transport(HttpTransport.Settings s) {
    return new HttpTransport(s);
  }

  // ------------------------------------------------------------------ the gate's counts

  static String countRefusedBeforeIo(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Request bad =
          new Request(
              p.uri(),
              "/_caravan/rpc/Billing/charge",
              List.of(new HttpField(FaultPeer.CALL_ID, Long.toString(id)), new HttpField("Content-Length", "1")),
              Env.SMALL,
              System.nanoTime() + TimeUnit.SECONDS.toNanos(2),
              env.observer(id));
      Recorder r = Recorder.plain();
      String refused = null;
      try {
        env.auto.start(bad, r);
      } catch (IllegalArgumentException e) {
        refused = e.getMessage();
      }
      check(refused != null, "a request with its own Content-Length was not refused");
      settle();
      check(!r.arrived(), "a refused request delivered an outcome");
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " refused=\"" + refused + "\"";
    }
  }

  static String countLookupFailedJdk(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      env.auto.start(env.request(URI.create("http://no-such-host.invalid:" + p.port()), id, Env.SMALL, t0, 20_000), r);
      Outcome o = r.await(25_000);
      check(
          o instanceof Outcome.NotSent n && n.stage() == Stage.LOOKUP && n.cause() instanceof UnknownHostException,
          "expected NotSent at LOOKUP with UnknownHostException, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " outcome=" + brief(o) + " lookupMs=" + ms(t0, r.at());
    }
  }

  static String countLookupFailed(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withResolver(new Env.TestResolver()));
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      t.start(env.request(URI.create("http://fail.test:" + p.port()), id, Env.SMALL, System.nanoTime(), 2000), r);
      Outcome o = r.await(3000);
      check(o instanceof Outcome.NotSent n && n.stage() == Stage.LOOKUP, "expected NotSent at LOOKUP, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countLookupLate(Env env) throws Exception {
    Env.TestResolver resolver = new Env.TestResolver();
    HttpTransport t = transport(HttpTransport.Settings.defaults().withResolver(resolver));
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      long deadline = t0 + TimeUnit.MILLISECONDS.toNanos(300);
      t.start(env.request(URI.create("http://slow.test:" + p.port()), id, Env.SMALL, t0, 300), r);
      Outcome o = r.await(2000);
      long late = onTime("the call", deadline, r.at());
      check(o instanceof Outcome.Expired e && e.stage() == Stage.LOOKUP, "expected Expired at LOOKUP, got " + o);
      check(!r.thread().equals(timerThread()), "delivered on the timer thread");
      sleepUntil(t0 + TimeUnit.MILLISECONDS.toNanos(Env.TestResolver.SLOW_MS + 500));
      check(resolver.returnedAt() != 0, "the lookup never returned");
      check(idleWithin(t, 200), "an I/O thread is still running after the lookup returned");
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " outcome=" + brief(o) + " lateMs=" + late + " lookupReturnedMs=" + ms(t0, resolver.returnedAt());
    }
  }

  static String countLookupAborted(Env env) throws Exception {
    Env.TestResolver resolver = new Env.TestResolver();
    HttpTransport t = transport(HttpTransport.Settings.defaults().withResolver(resolver));
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      Exchange x = t.start(env.request(URI.create("http://slow.test:" + p.port()), id, Env.SMALL, t0, 5000), r);
      sleepUntil(t0 + TimeUnit.MILLISECONDS.toNanos(200));
      boolean won = x.abort();
      check(won && r.arrived(), "abort did not end the call before returning");
      check(r.thread().equals(Thread.currentThread().getName()), "Aborted was not delivered on the aborting thread");
      check(r.outcome() instanceof Outcome.Aborted a && a.stage() == Stage.LOOKUP, "expected Aborted at LOOKUP, got " + r.outcome());
      sleepUntil(t0 + TimeUnit.MILLISECONDS.toNanos(Env.TestResolver.SLOW_MS + 500));
      check(resolver.returnedAt() != 0, "the lookup never returned");
      check(idleWithin(t, 200), "an I/O thread is still running after the lookup returned");
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " outcome=" + brief(r.outcome()) + " lookupReturnedMs=" + ms(t0, resolver.returnedAt());
    }
  }

  static String countRefusedConnection(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      p.stopListening();
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 3000), r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.NotSent n && n.stage() == Stage.CONNECT && n.cause() instanceof ConnectException, "expected NotSent at CONNECT, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,0,0");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countTlsUntrusted(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(env.tls.serverSocket(false), DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri("https", "localhost"), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.NotSent n && n.stage() == Stage.TLS && n.cause() instanceof SSLException, "expected NotSent at TLS, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,0");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countTlsWrongName(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withTls(env.tls.trusting()));
    try (FaultPeer p = FaultPeer.start(env.tls.serverSocket(false), DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      t.start(env.request(p.uri("https", "127.0.0.1"), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.NotSent n && n.stage() == Stage.TLS && n.cause() instanceof SSLException, "expected NotSent at TLS, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,0");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countDelivered(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 3000), r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == 200 && new String(rep.body(), StandardCharsets.UTF_8).equals(OK), "expected Reply 200, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countReplyDropped(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DROP)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 3000), r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.Failed f && f.stage() == Stage.HEAD && f.cause() instanceof EOFException, "expected Failed at HEAD, got " + o);
      check(o.stage().requestMayHaveArrived(), "a dropped reply must leave the delivery unknown");
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String countMany(Env env) throws Exception {
    try (FaultPeer deliver = FaultPeer.start(DELIVER);
        FaultPeer drop = FaultPeer.start(DROP)) {
      List<Long> ids = new ArrayList<>();
      List<Recorder> rs = new ArrayList<>();
      long t0 = System.nanoTime();
      for (int i = 0; i < 40; i++) {
        long id = env.next();
        Recorder r = Recorder.plain();
        env.auto.start(env.request(i % 2 == 0 ? deliver.uri() : drop.uri(), id, Env.SMALL, t0, 5000), r);
        ids.add(id);
        rs.add(r);
      }
      for (Recorder r : rs) {
        r.await(6000);
      }
      settle();
      int attempts = 0;
      int lines = 0;
      for (long id : ids) {
        int a = env.attempts(id);
        int l = deliver.lines(id) + drop.lines(id);
        check(a == 1 && l == 1, "call " + id + ": attempts " + a + ", request lines " + l);
        attempts += a;
        lines += l;
      }
      int accepted = deliver.accepted() + drop.accepted();
      check(attempts == 40 && lines == 40 && accepted == 40, "totals " + attempts + "," + accepted + "," + lines);
      return "calls=40 attempts=" + attempts + " accepted=" + accepted + " requestLines=" + lines;
    }
  }

  static String countControlSentTwice(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder first = Recorder.plain();
      Recorder second = Recorder.plain();
      long t0 = System.nanoTime();
      // the control: two deliberate requests for one call
      env.auto.start(env.request(p.uri(), id, Env.SMALL, t0, 3000), first);
      env.auto.start(env.request(p.uri(), id, Env.SMALL, t0, 3000), second);
      first.await(4000);
      second.await(4000);
      settle();
      String got = counts(env, id, p);
      boolean caught;
      try {
        expectCounts(got, "1,1,1");
        caught = false;
      } catch (AssertionError e) {
        caught = true;
      }
      check(caught, "the check accepted a call sent twice: " + got);
      return "counts=" + got + " check=failed-as-it-must";
    }
  }

  // ------------------------------------------------------------------ deadlines

  static String deadlineStalled(Env env, int status) throws Exception {
    try (FaultPeer p = FaultPeer.start(status < 0 ? HOLD_AFTER_REQUEST : stallHead(status))) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      long deadline = t0 + TimeUnit.MILLISECONDS.toNanos(700);
      env.auto.start(env.request(p.uri(), id, Env.SMALL, t0, 700), r);
      Outcome o = r.await(3000);
      long late = onTime("the call", deadline, r.at());
      if (status < 0) {
        check(o instanceof Outcome.Expired e && e.stage() == Stage.HEAD && e.head() == null, "expected Expired at HEAD, got " + o);
      } else {
        check(o instanceof Outcome.Expired e && e.stage() == Stage.BODY && e.head() != null && e.head().status() == status, "expected Expired at BODY with " + status + ", got " + o);
      }
      check(!r.thread().equals(timerThread()), "delivered on the timer thread");
      long end = p.conn(0).awaitEnd(1000);
      check(end != 0 && end - r.at() <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer was not released: " + p.conn(0).endKind);
      check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running");
      check(p.lines(id) == 1 && p.accepted() == 1, "counts " + counts(env, id, p));
      return "outcome=" + brief(o) + " lateMs=" + late + " peerSaw=" + p.conn(0).endKind + "@" + ms(r.at(), end) + "ms thread=" + r.thread();
    }
  }

  static String deadlineBlockedWrite(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.startSmallBuffer(HOLD_AFTER_FIRST_BYTE)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      long deadline = t0 + TimeUnit.MILLISECONDS.toNanos(700);
      env.auto.start(env.request(p.uri(), id, Env.BIG, t0, 700), r);
      Outcome o = r.await(3000);
      long late = onTime("the call", deadline, r.at());
      check(o instanceof Outcome.Expired e && e.stage() == Stage.WRITE, "expected Expired at WRITE, got " + o);
      check(idleWithin(env.auto, TOLERANCE_MS), "the blocked write is still running");
      FaultPeer.Conn c = p.conn(0);
      long released = System.nanoTime();
      c.release.countDown();
      long end = c.awaitEnd(2000);
      check(end != 0 && end - released <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer did not see the end: " + c.endKind);
      return "outcome=" + brief(o) + " lateMs=" + late + " peerSaw=" + c.endKind + "@" + ms(released, end) + "ms_after_release peerDrainedBytes=" + c.drained;
    }
  }

  static String deadlineConcurrent(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(stallHead(200))) {
      int n = 20;
      long t0 = System.nanoTime();
      List<Recorder> rs = new ArrayList<>();
      long[] deadlines = new long[n];
      for (int i = 0; i < n; i++) {
        long id = env.next();
        Recorder r = Recorder.plain();
        long d = 200 + 100L * i;
        deadlines[i] = t0 + TimeUnit.MILLISECONDS.toNanos(d);
        env.auto.start(env.request(p.uri(), id, Env.SMALL, t0, d), r);
        rs.add(r);
      }
      long worst = 0;
      for (int i = 0; i < n; i++) {
        Outcome o = rs.get(i).await(4000);
        check(o instanceof Outcome.Expired, "call " + i + ": expected Expired, got " + o);
        worst = Math.max(worst, onTime("call " + i, deadlines[i], rs.get(i).at()));
      }
      check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running");
      return "onTime=" + n + "/" + n + " deadlines=200..2100ms worstLateMs=" + worst;
    }
  }

  static String deadlinePast(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long now = System.nanoTime();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, now, -1), r);
      Outcome o = r.await(0); // told before start returned
      check(o instanceof Outcome.Expired e && e.stage() == Stage.QUEUED, "expected Expired at QUEUED, got " + o);
      check(r.thread().equals(Thread.currentThread().getName()), "delivered on " + r.thread());
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "0,0,0");
      return "counts=" + got + " outcome=" + brief(o) + " thread=" + r.thread();
    }
  }

  // ------------------------------------------------------------------ abort

  static String abortBlockedWrite(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.startSmallBuffer(HOLD_AFTER_FIRST_BYTE)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      Exchange x = env.auto.start(env.request(p.uri(), id, Env.BIG, System.nanoTime(), 5000), r);
      FaultPeer.Conn c = p.conn(0);
      c.firstByte.await(3, TimeUnit.SECONDS);
      Thread.sleep(300);
      long abortStarted = System.nanoTime();
      boolean won = x.abort();
      long abortReturned = System.nanoTime();
      check(won && r.arrived(), "abort did not end the call before returning");
      check(r.thread().equals(Thread.currentThread().getName()), "Aborted was not delivered on the aborting thread");
      check(r.outcome() instanceof Outcome.Aborted a && a.stage() == Stage.WRITE, "expected Aborted at WRITE, got " + r.outcome());
      check(!x.abort(), "a second abort decided again");
      c.release.countDown();
      long end = c.awaitEnd(2000);
      check(end != 0 && end - abortStarted <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer did not see the end: " + c.endKind);
      check(idleWithin(env.auto, TOLERANCE_MS), "the blocked write is still running");
      settle();
      check(r.calls() == 1, "delivered " + r.calls() + " times");
      return "abortCallMs=" + ms(abortStarted, abortReturned) + " outcome=" + brief(r.outcome()) + " peerSaw=" + c.endKind + "@" + ms(abortStarted, end) + "ms";
    }
  }

  static String abortWaitingForHead(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(HOLD_AFTER_REQUEST)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      Exchange x = env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
      while (p.lines(id) == 0) {
        Thread.sleep(2);
      }
      Thread.sleep(100);
      long abortStarted = System.nanoTime();
      check(x.abort(), "abort did not decide");
      check(r.outcome() instanceof Outcome.Aborted a && a.stage() == Stage.HEAD, "expected Aborted at HEAD, got " + r.outcome());
      long end = p.conn(0).awaitEnd(2000);
      check(end != 0 && end - abortStarted <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer did not see the end");
      check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running");
      return "outcome=" + brief(r.outcome()) + " peerSaw=" + p.conn(0).endKind + "@" + ms(abortStarted, end) + "ms";
    }
  }

  static String abortAfterReply(Env env) throws Exception {
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      Exchange x = env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 3000), r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.Reply, "expected Reply, got " + o);
      check(!x.abort(), "abort decided after the reply");
      settle();
      check(r.calls() == 1, "delivered " + r.calls() + " times");
      return "outcome=" + brief(o) + " abortAfter=false deliveries=1";
    }
  }

  // ------------------------------------------------------------------ short transfers

  static String shortCut(Env env, int status, String envelope) throws Exception {
    int n = envelope.getBytes(StandardCharsets.UTF_8).length;
    String response =
        "HTTP/1.1 " + status + " Cut\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: " + (n + 5) + "\r\n\r\n" + envelope;
    try (FaultPeer p = FaultPeer.start(answer(response))) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, t0, 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.ShortReply s && s.head().status() == status && s.cause() instanceof EOFException, "expected ShortReply " + status + ", got " + o);
      Outcome.ShortReply s = (Outcome.ShortReply) o;
      check(s.head().values("X-Caravan-Rpc-Version").equals(List.of("2")) && s.head().values("Content-Type").equals(List.of("application/json")), "headers not kept");
      check(ms(t0, r.at()) < 5000, "ended at the deadline, not at the short transfer");
      return "outcome=" + brief(o) + " headersKept=true partialBytesHandedOn=0 (a whole envelope of " + n + " bytes was sent, 5 short)";
    }
  }

  static String shortChunked(Env env) throws Exception {
    String response = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nTransfer-Encoding: chunked\r\n\r\n6\r\n{\"ok\":\r\n";
    try (FaultPeer p = FaultPeer.start(answer(response))) {
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), env.next(), Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.ShortReply s && s.head().status() == 200, "expected ShortReply 200, got " + o);
      return "outcome=" + brief(o);
    }
  }

  static String shortReset(Env env) throws Exception {
    FaultPeer.Script script =
        c -> {
          c.request();
          c.send("HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: 100\r\n\r\n{\"ok\":false");
          Thread.sleep(100);
          c.reset();
        };
    try (FaultPeer p = FaultPeer.start(script)) {
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), env.next(), Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.ShortReply s && s.head().status() == 401, "expected ShortReply 401, got " + o);
      return "outcome=" + brief(o);
    }
  }

  // ------------------------------------------------------------------ replies

  static Outcome.Reply expectReply(Env env, String response, int status, String body) throws Exception {
    try (FaultPeer p = FaultPeer.start(answer(response))) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == status && new String(rep.body(), StandardCharsets.UTF_8).equals(body), "expected Reply " + status + " with the body, got " + o);
      settle();
      expectCounts(counts(env, id, p), "1,1,1");
      return (Outcome.Reply) o;
    }
  }

  static String replyChunked(Env env) throws Exception {
    String a = "{\"ok\":";
    String b = OK.substring(a.length());
    String response =
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nTransfer-Encoding: chunked\r\n\r\n"
            + Integer.toHexString(a.length()) + ";ext=1\r\n" + a + "\r\n" + Integer.toHexString(b.length()) + "\r\n" + b + "\r\n0\r\nX-Trailer: t\r\n\r\n";
    return "outcome=" + brief(expectReply(env, response, 200, OK));
  }

  static String replyCloseDelimited(Env env) throws Exception {
    return "outcome=" + brief(expectReply(env, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\n\r\n" + OK, 200, OK));
  }

  static String replyHttp10(Env env) throws Exception {
    return "outcome=" + brief(expectReply(env, "HTTP/1.0 200 OK\r\nContent-Type: application/json\r\n\r\n" + OK, 200, OK));
  }

  static String reply421(Env env) throws Exception {
    FaultPeer.Script script =
        c -> {
          c.request();
          c.send(reply(421, "Misdirected Request", "", UNAUTHENTICATED));
          c.drain(1000);
        };
    try (FaultPeer p = FaultPeer.start(script)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == 421, "expected Reply 421, got " + o);
      Thread.sleep(500);
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String replyRedirects(Env env) throws Exception {
    StringBuilder out = new StringBuilder();
    for (int code : new int[] {301, 302, 303, 307, 308}) {
      try (FaultPeer target = FaultPeer.start(DELIVER)) {
        String location = target.uri() + "/_caravan/rpc/Billing/charge";
        try (FaultPeer p = FaultPeer.start(answer(reply(code, "Moved", "Location: " + location + "\r\n", "")))) {
          long id = env.next();
          Recorder r = Recorder.plain();
          env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
          Outcome o = r.await(6000);
          check(o instanceof Outcome.Reply rep && rep.head().status() == code, "expected Reply " + code + ", got " + o);
          Thread.sleep(300);
          expectCounts(counts(env, id, p), "1,1,1");
          check(target.accepted() == 0, code + ": the redirect target saw a connection");
          out.append(code).append("=Reply,target=0 ");
        }
      }
    }
    return out.toString().trim().replace(' ', ';');
  }

  static String replyKeepAliveIgnored(Env env) throws Exception {
    AtomicInteger second = new AtomicInteger();
    FaultPeer.Script script =
        c -> {
          if (c.request() == null) {
            return;
          }
          c.send(reply(200, "OK", "Connection: keep-alive\r\nKeep-Alive: timeout=5, max=100\r\n", OK));
          if (c.head() != null) {
            second.incrementAndGet();
          }
        };
    try (FaultPeer p = FaultPeer.start(script)) {
      long id1 = env.next();
      long id2 = env.next();
      Recorder r1 = Recorder.plain();
      Recorder r2 = Recorder.plain();
      env.auto.start(env.request(p.uri(), id1, Env.SMALL, System.nanoTime(), 5000), r1);
      check(r1.await(6000) instanceof Outcome.Reply, "first call: " + r1.outcome());
      env.auto.start(env.request(p.uri(), id2, Env.SMALL, System.nanoTime(), 5000), r2);
      check(r2.await(6000) instanceof Outcome.Reply, "second call: " + r2.outcome());
      Thread.sleep(300);
      check(p.accepted() == 2 && p.lines(id1) == 1 && p.lines(id2) == 1 && second.get() == 0, "connections " + p.accepted() + ", lines " + p.lines(id1) + "/" + p.lines(id2) + ", reused " + second.get());
      return "connections=2 requestLines=1+1 secondRequestOnAConnection=0";
    }
  }

  static String replyReset(Env env) throws Exception {
    FaultPeer.Script script =
        c -> {
          c.request();
          c.reset();
        };
    try (FaultPeer p = FaultPeer.start(script)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.Failed f && f.stage() == Stage.HEAD, "expected Failed at HEAD, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String earlyRefusal(Env env, boolean discard) throws Exception {
    byte[] big = new byte[4 << 20];
    Arrays.fill(big, (byte) 'a');
    FaultPeer.Script script =
        c -> {
          if (c.head() == null) {
            return;
          }
          c.send(reply(401, "Unauthorized", "Connection: close\r\n", UNAUTHENTICATED));
          if (discard) {
            c.drain(2000);
          }
          c.close();
        };
    try (FaultPeer p = FaultPeer.start(script)) {
      int saw401 = 0;
      List<String> others = new ArrayList<>();
      for (int i = 0; i < 30; i++) {
        Recorder r = Recorder.plain();
        env.auto.start(env.request(p.uri(), env.next(), big, System.nanoTime(), 5000), r);
        Outcome o = r.await(6000);
        if (o instanceof Outcome.Reply rep && rep.head().status() == 401 && new String(rep.body(), StandardCharsets.UTF_8).equals(UNAUTHENTICATED)) {
          saw401++;
        } else {
          others.add(brief(o));
        }
      }
      check(saw401 == 30, "read the 401 in " + saw401 + " of 30: " + others);
      return "read401=" + saw401 + "/30 connections=" + p.accepted() + " requestLines=" + p.requestLines();
    }
  }

  // ------------------------------------------------------------------ a blocked listener

  static String heldDeadline(Env env, long[] deadlinesMs) throws Exception {
    try (FaultPeer p = FaultPeer.startSmallBuffer(HOLD_AFTER_FIRST_BYTE)) {
      Recorder a = Recorder.holding();
      try {
        env.auto.start(env.request(p.uri(), env.next(), Env.BIG, System.nanoTime(), 500), a);
        a.await(3000);
        check(a.stillHeld(), "A's listener is not held");
        check(!a.thread().equals(timerThread()), "A was delivered on the timer thread");
        int n = deadlinesMs.length;
        List<Recorder> bs = new ArrayList<>();
        long[] deadlines = new long[n];
        for (int i = 0; i < n; i++) {
          Recorder b = Recorder.plain();
          long t0 = System.nanoTime();
          deadlines[i] = t0 + TimeUnit.MILLISECONDS.toNanos(deadlinesMs[i]);
          env.auto.start(env.request(p.uri(), env.next(), Env.BIG, t0, deadlinesMs[i]), b);
          bs.add(b);
        }
        StringBuilder els = new StringBuilder();
        for (int i = 0; i < n; i++) {
          Outcome o = bs.get(i).await(deadlinesMs[i] + 2000);
          check(o instanceof Outcome.Expired e && e.stage() == Stage.WRITE, "B" + i + ": expected Expired at WRITE, got " + o);
          long late = onTime("B" + i, deadlines[i], bs.get(i).at());
          els.append(i == 0 ? "" : ",").append(deadlinesMs[i]).append("+").append(late);
        }
        check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running while A's listener is held");
        check(a.stillHeld(), "A's listener was released early");
        return "A=" + brief(a.outcome()) + " A_thread=" + a.thread() + " B_deadline+lateMs=[" + els + "] inFlightWhileAHeld=0 A_stillHeld=true";
      } finally {
        a.release();
      }
    }
  }

  static String heldAbort(Env env) throws Exception {
    try (FaultPeer pa = FaultPeer.startSmallBuffer(HOLD_AFTER_FIRST_BYTE);
        FaultPeer pc = FaultPeer.startSmallBuffer(HOLD_AFTER_FIRST_BYTE)) {
      Recorder a = Recorder.holding();
      try {
        env.auto.start(env.request(pa.uri(), env.next(), Env.BIG, System.nanoTime(), 500), a);
        a.await(3000);
        Recorder cr = Recorder.plain();
        Exchange c = env.auto.start(env.request(pc.uri(), env.next(), Env.BIG, System.nanoTime(), 5000), cr);
        FaultPeer.Conn conn = pc.conn(0);
        conn.firstByte.await(3, TimeUnit.SECONDS);
        Thread.sleep(300);
        long abortStarted = System.nanoTime();
        check(c.abort() && cr.outcome() instanceof Outcome.Aborted, "C was not aborted: " + cr.outcome());
        long abortMs = ms(abortStarted, System.nanoTime());
        conn.release.countDown();
        long end = conn.awaitEnd(2000);
        check(end != 0 && end - abortStarted <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "C's peer did not see the end: " + conn.endKind);
        check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running while A's listener is held");
        check(a.stillHeld(), "A's listener was released early");
        return "A=" + brief(a.outcome()) + " C_abortCallMs=" + abortMs + " C_peerSaw=" + conn.endKind + "@" + ms(abortStarted, end) + "ms inFlightWhileAHeld=0 A_stillHeld=true";
      } finally {
        a.release();
      }
    }
  }

  static String heldAfterReply(Env env) throws Exception {
    try (FaultPeer pa = FaultPeer.start(DELIVER);
        FaultPeer pb = FaultPeer.start(HOLD_AFTER_REQUEST)) {
      Recorder a = Recorder.holding();
      try {
        env.auto.start(env.request(pa.uri(), env.next(), Env.SMALL, System.nanoTime(), 3000), a);
        check(a.await(4000) instanceof Outcome.Reply, "A: " + a.outcome());
        Recorder b = Recorder.plain();
        long t0 = System.nanoTime();
        env.auto.start(env.request(pb.uri(), env.next(), Env.SMALL, t0, 400), b);
        Outcome o = b.await(2000);
        check(o instanceof Outcome.Expired, "B: expected Expired, got " + o);
        long late = onTime("B", t0 + TimeUnit.MILLISECONDS.toNanos(400), b.at());
        check(idleWithin(env.auto, TOLERANCE_MS), "an I/O thread is still running while A's listener is held");
        check(a.stillHeld(), "A's listener was released early");
        return "A=" + brief(a.outcome()) + " A_thread=" + a.thread() + " B_lateMs=" + late + " A_stillHeld=true";
      } finally {
        a.release();
      }
    }
  }

  /**
   * As many listeners as the JVM has processors compute, on the threads their outcomes came on: on
   * virtual threads that is every carrier, which only blocking gives back. Another call still ends on time.
   */
  static String heldByComputing(Env env, boolean replied) throws Exception {
    int n = Runtime.getRuntime().availableProcessors();
    AtomicInteger computing = new AtomicInteger();
    AtomicBoolean stop = new AtomicBoolean();
    try (FaultPeer pa = FaultPeer.start(replied ? DELIVER : HOLD_AFTER_REQUEST);
        FaultPeer pb = FaultPeer.start(HOLD_AFTER_REQUEST)) {
      long t0 = System.nanoTime();
      for (int i = 0; i < n; i++) {
        env.auto.start(env.request(pa.uri(), env.next(), Env.SMALL, t0, replied ? 3000 : 300), o -> {
          computing.incrementAndGet();
          long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(3);
          while (!stop.get() && System.nanoTime() < until) {
            Thread.onSpinWait();
          }
          computing.decrementAndGet();
        });
      }
      long begun = System.nanoTime() + TimeUnit.SECONDS.toNanos(3);
      while (computing.get() < n && System.nanoTime() < begun) {
        Thread.sleep(1);
      }
      check(computing.get() == n, computing.get() + " of " + n + " listeners compute");
      Recorder b = Recorder.plain();
      long t1 = System.nanoTime();
      env.auto.start(env.request(pb.uri(), env.next(), Env.SMALL, t1, 300), b);
      Outcome o = b.await(6000);
      int still = computing.get();
      check(o instanceof Outcome.Expired, "B: expected Expired, got " + o);
      long late = onTime("B", t1 + TimeUnit.MILLISECONDS.toNanos(300), b.at());
      check(still == n, "only " + still + " of " + n + " listeners still computed when B ended");
      check(!b.thread().equals(timerThread()), "B was delivered on the timer thread");
      return "computing=" + n + " B_lateMs=" + late + " B_thread=" + b.thread();
    } finally {
      stop.set(true);
    }
  }

  static String heldManyPlatform(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withThreads(HttpTransport.Threads.PLATFORM).withMaxInFlight(4));
    List<Recorder> held = new ArrayList<>();
    try (FaultPeer stall = FaultPeer.start(stallHead(200));
        FaultPeer deliver = FaultPeer.start(DELIVER)) {
      long t0 = System.nanoTime();
      long deadline = t0 + TimeUnit.MILLISECONDS.toNanos(300);
      for (int i = 0; i < 4; i++) {
        Recorder r = Recorder.holding();
        t.start(env.request(stall.uri(), env.next(), Env.SMALL, t0, 300), r);
        held.add(r);
      }
      long worst = 0;
      for (Recorder r : held) {
        check(r.await(2000) instanceof Outcome.Expired, "expected Expired, got " + r.outcome());
        worst = Math.max(worst, onTime("a held call", deadline, r.at()));
      }
      // four listeners held, four slots: sixteen more calls still run and end on time
      long t1 = System.nanoTime();
      long deadline1 = t1 + TimeUnit.MILLISECONDS.toNanos(300);
      List<Recorder> more = new ArrayList<>();
      for (int i = 0; i < 16; i++) {
        Recorder r = Recorder.holding();
        t.start(env.request(stall.uri(), env.next(), Env.SMALL, t1, 300), r);
        more.add(r);
      }
      int queuedExpired = 0;
      for (Recorder r : more) {
        Outcome o = r.await(2000);
        check(o instanceof Outcome.Expired, "expected Expired, got " + o);
        worst = Math.max(worst, onTime("a later call", deadline1, r.at()));
        if (o.stage() == Stage.QUEUED) {
          queuedExpired++;
        }
      }
      held.addAll(more);
      check(idleWithin(t, TOLERANCE_MS), "I/O threads still running while twenty listeners are held");
      Recorder fresh = Recorder.plain();
      t.start(env.request(deliver.uri(), env.next(), Env.SMALL, System.nanoTime(), 2000), fresh);
      check(fresh.await(3000) instanceof Outcome.Reply, "a new call did not complete while twenty listeners were held: " + fresh.outcome());
      for (Recorder r : held) {
        check(r.stillHeld(), "a listener was released early");
      }
      return "platformThreads=true bound=4 heldListeners=20 worstLateMs=" + worst + " expiredAtQueued=" + queuedExpired + " newCallWhileHeld=Reply";
    } finally {
      for (Recorder r : held) {
        r.release();
      }
    }
  }

  // ------------------------------------------------------------------ TLS

  static String tlsTrusted(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withTls(env.tls.trusting()));
    try (FaultPeer p = FaultPeer.start(env.tls.serverSocket(false), DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      t.start(env.request(p.uri("https", "localhost"), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == 200, "expected Reply 200, got " + o);
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o);
    }
  }

  static String tlsStalledHandshake(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withTls(env.tls.trusting()));
    try (FaultPeer p = FaultPeer.start(c -> c.drain(15_000))) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      long deadline = t0 + TimeUnit.MILLISECONDS.toNanos(700);
      t.start(env.request(p.uri("https", "localhost"), id, Env.SMALL, t0, 700), r);
      Outcome o = r.await(3000);
      long late = onTime("the call", deadline, r.at());
      check(o instanceof Outcome.Expired e && e.stage() == Stage.TLS, "expected Expired at TLS, got " + o);
      long end = p.conn(0).awaitEnd(1000);
      check(end != 0 && end - r.at() <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer was not released");
      check(idleWithin(t, TOLERANCE_MS), "the handshake is still running");
      String got = counts(env, id, p);
      expectCounts(got, "1,1,0");
      return "counts=" + got + " outcome=" + brief(o) + " lateMs=" + late + " peerSaw=" + p.conn(0).endKind + "@" + ms(r.at(), end) + "ms";
    }
  }

  static String tlsBlockedWrite(Env env, boolean abort) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withTls(env.tls.trusting()));
    try (FaultPeer p = FaultPeer.start(env.tls.serverSocket(true), HOLD_AFTER_FIRST_BYTE)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      long t0 = System.nanoTime();
      long ms = abort ? 5000 : 900;
      Exchange x = t.start(env.request(p.uri("https", "localhost"), id, Env.BIG, t0, ms), r);
      FaultPeer.Conn c = p.conn(0);
      check(c.firstByte.await(3, TimeUnit.SECONDS), "the handshake did not finish");
      String timing;
      if (abort) {
        Thread.sleep(300);
        long abortStarted = System.nanoTime();
        check(x.abort() && r.outcome() instanceof Outcome.Aborted a && a.stage() == Stage.WRITE, "expected Aborted at WRITE, got " + r.outcome());
        timing = "abortCallMs=" + ms(abortStarted, System.nanoTime());
      } else {
        Outcome o = r.await(3000);
        check(o instanceof Outcome.Expired e && e.stage() == Stage.WRITE, "expected Expired at WRITE, got " + o);
        timing = "lateMs=" + onTime("the call", t0 + TimeUnit.MILLISECONDS.toNanos(ms), r.at());
      }
      check(idleWithin(t, TOLERANCE_MS), "the blocked TLS write is still running");
      long released = System.nanoTime();
      c.release.countDown();
      long end = c.awaitEnd(2000);
      check(end != 0 && end - released <= TimeUnit.MILLISECONDS.toNanos(TOLERANCE_MS), "the peer did not see the end: " + c.endKind);
      return "outcome=" + brief(r.outcome()) + " " + timing + " peerSaw=" + c.endKind + "@" + ms(released, end) + "ms_after_release";
    }
  }

  // ------------------------------------------------------------------ heads and bodies

  static Outcome failedHead(Env env, HttpTransport t, String response) throws Exception {
    try (FaultPeer p = FaultPeer.start(answer(response))) {
      long id = env.next();
      Recorder r = Recorder.plain();
      t.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 5000), r);
      Outcome o = r.await(6000);
      check(o instanceof Outcome.Failed f && f.stage() == Stage.HEAD, "expected Failed at HEAD, got " + o);
      settle();
      expectCounts(counts(env, id, p), "1,1,1");
      return o;
    }
  }

  static String headOverBound(Env env, int bound) throws Exception {
    HttpTransport t = bound == HttpTransport.DEFAULT_MAX_HEAD_BYTES ? env.auto : transport(HttpTransport.Settings.defaults().withMaxHeadBytes(bound));
    StringBuilder head = new StringBuilder("HTTP/1.1 200 OK\r\n");
    String pad = "X-Pad: " + "a".repeat(1000) + "\r\n";
    while (head.length() <= bound) {
      head.append(pad);
    }
    head.append("Content-Length: 0\r\n\r\n");
    Outcome o = failedHead(env, t, head.toString());
    String message = ((Outcome.Failed) o).cause().getMessage();
    check(message.contains("head over " + bound + " bytes"), "wrong reason: " + message);
    return "bound=" + bound + " sent=" + head.length() + " outcome=" + brief(o);
  }

  static String headInterim(Env env) throws Exception {
    String response = "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early Hints\r\nLink: </a>; rel=preload\r\n\r\n" + reply(200, "OK", "", OK);
    Outcome.Reply rep = expectReply(env, response, 200, OK);
    check(rep.head().values("Link").isEmpty(), "an interim head's fields reached the final head");
    return "interim=100,103 outcome=" + brief(rep);
  }

  static String headManyInterim(Env env, int n) throws Exception {
    String response = "HTTP/1.1 100 Continue\r\n\r\n".repeat(n) + reply(200, "OK", "", OK);
    if (n <= Call.MAX_INTERIM) {
      return "interim=" + n + " outcome=" + brief(expectReply(env, response, 200, OK));
    }
    return "interim=" + n + " outcome=" + brief(failedHead(env, env.auto, response));
  }

  static String head101(Env env) throws Exception {
    return "outcome=" + brief(failedHead(env, env.auto, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\n\r\n"));
  }

  static String headMalformed(Env env) throws Exception {
    return "outcome=" + brief(failedHead(env, env.auto, "HTTP/2 200\r\nContent-Length: 0\r\n\r\n"));
  }

  static String bodyOverLimit(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withMaxBodyBytes(1024));
    StringBuilder out = new StringBuilder();
    String big = "x".repeat(2048);
    String[] responses = {
      "HTTP/1.1 200 OK\r\nContent-Length: 2048\r\n\r\n" + big,
      "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n800\r\n" + big + "\r\n0\r\n\r\n",
      "HTTP/1.1 200 OK\r\n\r\n" + big
    };
    for (String response : responses) {
      try (FaultPeer p = FaultPeer.start(answer(response))) {
        Recorder r = Recorder.plain();
        t.start(env.request(p.uri(), env.next(), Env.SMALL, System.nanoTime(), 5000), r);
        Outcome o = r.await(6000);
        check(o instanceof Outcome.ShortReply s && s.head().status() == 200, "expected ShortReply 200, got " + o);
        out.append(brief(o)).append(';');
      }
    }
    return "limit=1024 sent=2048 framings=length,chunked,close outcomes=" + out;
  }

  // ------------------------------------------------------------------ addresses, lookup, proxies

  static String ipv6Literal(Env env) throws Exception {
    InetAddress v6 = InetAddress.getByName("::1");
    AtomicReference<String> host = new AtomicReference<>();
    FaultPeer.Script script =
        c -> {
          FaultPeer.Head h = c.request();
          if (h != null) {
            host.set(h.value("Host"));
            c.send(reply(200, "OK", "", OK));
          }
          c.drain(2000);
        };
    FaultPeer p;
    try {
      p = FaultPeer.start(new InetSocketAddress(v6, 0), script);
    } catch (IOException e) {
      throw new AssertionError("this environment has no IPv6 loopback address: " + e);
    }
    try (p) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(URI.create("http://[::1]:" + p.port()), id, Env.SMALL, System.nanoTime(), 3000), r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == 200, "expected Reply 200, got " + o);
      check(("[::1]:" + p.port()).equals(host.get()), "Host was " + host.get());
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o) + " host=" + host.get();
    }
  }

  static String jdkResolverLocalhost(Env env) throws Exception {
    InetAddress local = InetAddress.getByName("localhost");
    AtomicReference<InetSocketAddress> seen = new AtomicReference<>();
    try (FaultPeer p = FaultPeer.start(new InetSocketAddress(local, 0), DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      Request base = env.request(URI.create("http://localhost:" + p.port()), id, Env.SMALL, System.nanoTime(), 3000);
      AttemptObserver counting = env.observer(id);
      Request req =
          new Request(
              base.peer(), base.path(), base.headers(), base.body(), base.deadlineNanos(),
              address -> {
                seen.set(address);
                counting.beforeConnect(address);
              });
      env.auto.start(req, r);
      Outcome o = r.await(4000);
      check(o instanceof Outcome.Reply rep && rep.head().status() == 200, "expected Reply 200, got " + o);
      check(seen.get() != null && seen.get().getAddress().equals(local), "connected to " + seen.get());
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " outcome=" + brief(o) + " localhost=" + local.getHostAddress();
    }
  }

  /** A proxy selector that sends every plain socket to a SOCKS proxy on a port where nothing listens, and counts. */
  static final class DeadSocksSelector extends ProxySelector {
    final AtomicInteger asked = new AtomicInteger();
    private final InetSocketAddress dead;

    DeadSocksSelector() throws IOException {
      try (ServerSocket s = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
        dead = new InetSocketAddress(s.getInetAddress(), s.getLocalPort());
      }
    }

    @Override
    public List<Proxy> select(URI uri) {
      asked.incrementAndGet();
      return List.of(new Proxy(Proxy.Type.SOCKS, dead));
    }

    @Override
    public void connectFailed(URI uri, SocketAddress sa, IOException ioe) {}

    int port() {
      return dead.getPort();
    }
  }

  static String proxySelectorNeverAsked(Env env) throws Exception {
    ProxySelector saved = ProxySelector.getDefault();
    DeadSocksSelector selector = new DeadSocksSelector();
    ProxySelector.setDefault(selector);
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long id = env.next();
      Recorder r = Recorder.plain();
      env.auto.start(env.request(p.uri(), id, Env.SMALL, System.nanoTime(), 3000), r);
      check(r.await(4000) instanceof Outcome.Reply, "expected Reply, got " + r.outcome());
      int byTransport = selector.asked.getAndSet(0);
      String control;
      try (Socket plain = new Socket()) {
        plain.connect(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), p.port()), 1000);
        control = "connected";
      } catch (IOException e) {
        control = "failed(" + e.getClass().getSimpleName() + ")";
      }
      check(byTransport == 0, "the transport asked the proxy selector " + byTransport + " times");
      check(selector.asked.get() >= 1 && control.startsWith("failed"), "the control (a plain new Socket) was not sent to the dead proxy, so the check shows nothing");
      settle();
      String got = counts(env, id, p);
      expectCounts(got, "1,1,1");
      return "counts=" + got + " selectorCallsByTransport=" + byTransport + " control_plainSocket=asked" + selector.asked.get() + "," + control;
    } finally {
      ProxySelector.setDefault(saved);
    }
  }

  // ------------------------------------------------------------------ the bound on calls in flight

  static String boundQueuedExpires(Env env) throws Exception {
    HttpTransport t = transport(HttpTransport.Settings.defaults().withThreads(HttpTransport.Threads.PLATFORM).withMaxInFlight(2));
    try (FaultPeer p = FaultPeer.start(HOLD_AFTER_REQUEST)) {
      long now = System.nanoTime();
      Recorder ra = Recorder.plain();
      Recorder rb = Recorder.plain();
      Exchange a = t.start(env.request(p.uri(), env.next(), Env.SMALL, now, 10_000), ra);
      Exchange b = t.start(env.request(p.uri(), env.next(), Env.SMALL, now, 10_000), rb);
      while (p.requestLines() < 2) {
        Thread.sleep(2);
      }
      long idC = env.next();
      Recorder rc = Recorder.plain();
      long t0 = System.nanoTime();
      t.start(env.request(p.uri(), idC, Env.SMALL, t0, 300), rc);
      Outcome oc = rc.await(2000);
      long late = onTime("the call over the bound", t0 + TimeUnit.MILLISECONDS.toNanos(300), rc.at());
      check(oc instanceof Outcome.Expired e && e.stage() == Stage.QUEUED, "expected Expired at QUEUED, got " + oc);
      check(env.attempts(idC) == 0 && p.accepted() == 2, "the call over the bound made an attempt");
      Thread.sleep(50);
      check(t.waiting() == 0, "an expired call is still waiting");
      long idD = env.next();
      Recorder rd = Recorder.plain();
      Exchange d = t.start(env.request(p.uri(), idD, Env.SMALL, System.nanoTime(), 10_000), rd);
      Thread.sleep(200);
      check(env.attempts(idD) == 0 && t.waiting() == 1, "the fourth call did not wait");
      check(a.abort(), "A was not aborted");
      long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(2);
      while (p.lines(idD) == 0 && System.nanoTime() < until) {
        Thread.sleep(2);
      }
      check(env.attempts(idD) == 1 && p.lines(idD) == 1, "the waiting call did not start when a slot was freed");
      b.abort();
      d.abort();
      check(idleWithin(t, 500), "I/O threads still running");
      return "bound=2 overTheBound=" + brief(oc) + " lateMs=" + late + " attempts=0 waitingCallStartedOnRelease=true";
    }
  }

  static String boundLookupHoldsSlot(Env env) throws Exception {
    Env.TestResolver resolver = new Env.TestResolver();
    HttpTransport t = transport(HttpTransport.Settings.defaults().withThreads(HttpTransport.Threads.PLATFORM).withMaxInFlight(1).withResolver(resolver));
    try (FaultPeer p = FaultPeer.start(DELIVER)) {
      long idA = env.next();
      Recorder ra = Recorder.plain();
      long t0 = System.nanoTime();
      t.start(env.request(URI.create("http://slow.test:" + p.port()), idA, Env.SMALL, t0, 200), ra);
      Outcome oa = ra.await(1000);
      check(oa instanceof Outcome.Expired e && e.stage() == Stage.LOOKUP, "expected Expired at LOOKUP, got " + oa);
      onTime("A", t0 + TimeUnit.MILLISECONDS.toNanos(200), ra.at());
      long idB = env.next();
      AtomicLong attemptedAt = new AtomicLong();
      AttemptObserver counting = env.observer(idB);
      Request base = env.request(p.uri(), idB, Env.SMALL, System.nanoTime(), 3000);
      Request req =
          new Request(
              base.peer(), base.path(), base.headers(), base.body(), base.deadlineNanos(),
              address -> {
                attemptedAt.set(System.nanoTime());
                counting.beforeConnect(address);
              });
      Recorder rb = Recorder.plain();
      t.start(req, rb);
      check(rb.await(3000) instanceof Outcome.Reply, "B: expected Reply, got " + rb.outcome());
      check(resolver.returnedAt() != 0 && attemptedAt.get() - resolver.returnedAt() >= 0, "B started before A's lookup thread gave back its slot");
      check(env.attempts(idA) == 0 && env.attempts(idB) == 1, "attempts A=" + env.attempts(idA) + " B=" + env.attempts(idB));
      return "bound=1 A=" + brief(oa) + " A_lookupReturnedMs=" + ms(t0, resolver.returnedAt()) + " B_attemptedMs=" + ms(t0, attemptedAt.get()) + " B=Reply";
    }
  }
}
