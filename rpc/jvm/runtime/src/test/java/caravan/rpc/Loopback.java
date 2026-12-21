package caravan.rpc;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpField;
import caravan.rpc.internal.http.Outcome;
import caravan.rpc.internal.http.OutcomeListener;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.ResponseHead;
import caravan.rpc.internal.http.Stage;
import caravan.rpc.internal.http.Transport;
import java.io.IOException;
import java.net.ConnectException;
import java.net.InetSocketAddress;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * A transport for tests of the call layer: each exchange is answered in this process by the
 * dispatcher registered for the peer's authority, as an HTTP layer would hand it over, on a thread
 * of its own. It keeps the seam's promises that the call layer relies on: one outcome per exchange,
 * never delivered from inside {@code start} or on the timer thread, an abort decided on the
 * aborting thread, and the attempt observer called once before "connecting". It counts what it is
 * given, and it can hold exchanges unanswered until they are aborted or expire.
 */
final class Loopback implements Transport {
  private static final ScheduledExecutorService TIMER = Executors.newSingleThreadScheduledExecutor(runnable -> {
    Thread thread = new Thread(runnable, "loopback-timer");
    thread.setDaemon(true);
    return thread;
  });

  final Map<String, Dispatcher> peers = new ConcurrentHashMap<>();
  final AtomicInteger starts = new AtomicInteger();
  final AtomicInteger attempts = new AtomicInteger();
  final AtomicInteger requests = new AtomicInteger();
  final AtomicInteger aborts = new AtomicInteger();
  final List<Request> sent = Collections.synchronizedList(new ArrayList<>());
  final List<byte[]> bodies = Collections.synchronizedList(new ArrayList<>());
  volatile boolean hold;

  /** Serves {@code dispatcher} at {@code authority} ({@code host:port}). */
  Loopback serve(String authority, Dispatcher dispatcher) {
    peers.put(authority, dispatcher);
    return this;
  }

  @Override
  public Exchange start(Request request, OutcomeListener listener) {
    String scheme = request.peer().getScheme();
    if (!"http".equals(scheme) && !"https".equals(scheme)) {
      throw new IllegalArgumentException("not an http or https peer: " + request.peer());
    }
    starts.incrementAndGet();
    Call call = new Call(listener);
    long delay = request.deadlineNanos() - System.nanoTime();
    TIMER.schedule(() -> new Thread(() -> call.decide(new Outcome.Expired(call.stage, null))).start(), Math.max(0, delay), TimeUnit.NANOSECONDS);
    Thread io = new Thread(() -> run(request, call), "loopback-io");
    io.setDaemon(true);
    io.start();
    return call;
  }

  private void run(Request request, Call call) {
    String host = request.peer().getHost();
    int port = request.peer().getPort();
    call.stage = Stage.CONNECT;
    if (call.decided.get()) {
      return;
    }
    if (request.observer() != null) {
      try {
        request.observer().beforeConnect(InetSocketAddress.createUnresolved(host, port < 0 ? 80 : port));
      } catch (RuntimeException e) {
        call.decide(new Outcome.NotSent(Stage.CONNECT, new IOException("the attempt observer threw", e)));
        return;
      }
    }
    attempts.incrementAndGet();
    Dispatcher dispatcher = peers.get(host + ":" + port);
    if (dispatcher == null) {
      call.decide(new Outcome.NotSent(Stage.CONNECT, new ConnectException("Connection refused")));
      return;
    }
    call.stage = Stage.WRITE;
    requests.incrementAndGet();
    sent.add(request);
    bodies.add(request.body().clone());
    call.stage = Stage.HEAD;
    if (hold) {
      try {
        call.released.await();
      } catch (InterruptedException e) {
        Thread.currentThread().interrupt();
      }
      return;
    }
    List<Dispatcher.Header> headers = new ArrayList<>();
    for (HttpField field : request.headers()) {
      headers.add(new Dispatcher.Header(field.name(), field.value()));
    }
    byte[] body = request.body();
    Dispatcher.Head head = new Dispatcher.Head("POST", request.path(), headers, Dispatcher.Framing.length(body.length));
    Dispatcher.Response response = dispatcher.dispatch(head, limit -> body.length > limit ? null : body.clone()).join();
    List<HttpField> fields = new ArrayList<>();
    for (Dispatcher.Header header : response.headers()) {
      fields.add(new HttpField(header.name(), header.value()));
    }
    call.decide(new Outcome.Reply(new ResponseHead(response.status(), "", fields), response.body()));
  }

  /** One exchange: decided once. */
  final class Call implements Exchange {
    private final OutcomeListener listener;
    final AtomicBoolean decided = new AtomicBoolean();
    final CountDownLatch released = new CountDownLatch(1);
    volatile Stage stage = Stage.QUEUED;

    Call(OutcomeListener listener) {
      this.listener = listener;
    }

    boolean decide(Outcome outcome) {
      if (!decided.compareAndSet(false, true)) {
        return false;
      }
      released.countDown();
      listener.onOutcome(outcome);
      return true;
    }

    @Override
    public boolean abort() {
      boolean ended = decide(new Outcome.Aborted(stage));
      if (ended) {
        aborts.incrementAndGet();
      }
      return ended;
    }
  }
}
