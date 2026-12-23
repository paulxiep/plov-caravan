package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.io.InputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * Exchanges ended at the moment they begin to write, by their deadline or by an abort. A caller
 * that is told its request cannot have arrived may send it again, so that must never be said of one
 * of which the peer received a byte. The peer reads every connection to its end and never answers.
 */
class FirstWriteTest {
  private static final int EXCHANGES = 3000;
  private static final int SIDE_BY_SIDE = 3;

  /** Counts the bytes of each exchange by the number in its request's path. */
  private static final class CountingPeer implements AutoCloseable {
    final ServerSocket server = new ServerSocket(0, 1024, InetAddress.getByName("127.0.0.1"));
    final ExecutorService readers = Executors.newCachedThreadPool(CountingPeer::daemon);
    final Map<Integer, Long> bytes = new ConcurrentHashMap<>();
    final AtomicInteger unread = new AtomicInteger();

    CountingPeer() throws IOException {
      daemon(this::accept).start();
    }

    private static Thread daemon(Runnable r) {
      Thread t = new Thread(r, "first-write-test-peer");
      t.setDaemon(true);
      return t;
    }

    private void accept() {
      while (true) {
        try {
          Socket s = server.accept();
          unread.incrementAndGet();
          readers.execute(() -> read(s));
        } catch (IOException e) {
          return; // closed: the test is over
        }
      }
    }

    private void read(Socket s) {
      StringBuilder start = new StringBuilder();
      long count = 0;
      try (s) {
        InputStream in = s.getInputStream();
        byte[] piece = new byte[4096];
        int n;
        while ((n = in.read(piece)) >= 0) {
          count += n;
          start.append(new String(piece, 0, Math.min(n, 64), StandardCharsets.ISO_8859_1));
        }
      } catch (IOException e) {
        // a reset: what came before it counts
      }
      if (count > 0) {
        String line = start.toString();
        int from = "POST /".length();
        int to = line.indexOf(' ', from);
        // Bytes that name no exchange count as those of exchange -1, which the test refuses.
        bytes.merge(to < 0 ? -1 : Integer.parseInt(line.substring(from, to)), count, Long::sum);
      }
      unread.decrementAndGet();
    }

    URI uri() {
      return URI.create("http://127.0.0.1:" + server.getLocalPort());
    }

    /** Waits until every connection made so far has been read to its end: they are accepted in order, this one last. */
    void drained() throws Exception {
      try (Socket last = new Socket(server.getInetAddress(), server.getLocalPort())) {
        last.getOutputStream().write("POST /0 ".getBytes(StandardCharsets.ISO_8859_1));
      }
      Until.holds("every connection is read", () -> bytes.containsKey(0) && unread.get() == 0);
    }

    @Override
    public void close() throws IOException {
      server.close();
      readers.shutdown();
    }
  }

  private static Request request(CountingPeer peer, int number, long deadline, AttemptObserver observer) {
    return new Request(peer.uri(), "/" + number, List.of(), Env.SMALL, deadline, observer);
  }

  /** Ends one exchange about {@code nanos} after its beginning. */
  private interface Ending {
    Outcome end(HttpTransport transport, CountingPeer peer, int number, long nanos) throws InterruptedException;
  }

  @Test
  void aDeadlineAtTheFirstWriteNeverHidesARequestThatArrived() throws Exception {
    endAtTheFirstWrite(
        "deadline",
        (transport, peer, number, nanos) -> {
          Recorder recorder = Recorder.plain();
          transport.start(request(peer, number, System.nanoTime() + nanos, null), recorder);
          return recorder.await(10_000);
        });
  }

  @Test
  void anAbortAtTheFirstWriteNeverHidesARequestThatArrived() throws Exception {
    endAtTheFirstWrite(
        "abort",
        (transport, peer, number, nanos) -> {
          Recorder recorder = Recorder.plain();
          AtomicInteger connecting = new AtomicInteger();
          long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(20);
          Exchange exchange = transport.start(request(peer, number, deadline, address -> connecting.set(1)), recorder);
          while (connecting.get() == 0 && !recorder.arrived()) {
            Thread.onSpinWait();
          }
          long from = System.nanoTime();
          while (System.nanoTime() - from < nanos) {
            Thread.onSpinWait();
          }
          assertTrue(exchange.abort(), "it had ended: " + recorder.outcome());
          return recorder.await(10_000);
        });
  }

  /**
   * On both kinds of threads. Each side finds the moment for itself: it ends the next exchange a
   * little later when the last had not begun to write, and a little earlier when it had.
   */
  private static void endAtTheFirstWrite(String by, Ending ending) throws Exception {
    for (HttpTransport.Threads threads : HttpTransport.Threads.values()) {
      HttpTransport transport = new HttpTransport(HttpTransport.Settings.defaults().withThreads(threads));
      Map<Integer, Outcome> outcomes = new ConcurrentHashMap<>();
      AtomicInteger numbers = new AtomicInteger();
      Map<Integer, Throwable> failures = new ConcurrentHashMap<>();
      try (CountingPeer peer = new CountingPeer()) {
        Thread[] sides = new Thread[SIDE_BY_SIDE];
        for (int i = 0; i < sides.length; i++) {
          int side = i;
          sides[i] =
              new Thread(
                  () -> {
                    try {
                      long nanos = 200_000;
                      int number;
                      while ((number = numbers.incrementAndGet()) <= EXCHANGES) {
                        Outcome outcome = ending.end(transport, peer, number, nanos);
                        outcomes.put(number, outcome);
                        long step = ThreadLocalRandom.current().nextLong(20_000);
                        nanos = Math.max(0, outcome.stage().requestMayHaveArrived() ? nanos - step : nanos + step);
                      }
                    } catch (Throwable t) {
                      failures.put(side, t);
                    }
                  },
                  "first-write-test-" + side);
          sides[i].start();
        }
        for (Thread side : sides) {
          side.join();
        }
        assertEquals(Map.of(), failures);
        Until.holds("every exchange's thread is done", () -> transport.inFlight() == 0);
        peer.drained();
        int notSent = 0;
        int unknown = 0;
        int arrived = 0;
        assertEquals(EXCHANGES, outcomes.size());
        assertEquals(null, peer.bytes.get(-1), "bytes of no known exchange");
        for (Map.Entry<Integer, Outcome> e : outcomes.entrySet()) {
          long bytes = peer.bytes.getOrDefault(e.getKey(), 0L);
          if (e.getValue().stage().requestMayHaveArrived()) {
            unknown++;
            arrived += bytes > 0 ? 1 : 0;
          } else {
            notSent++;
            assertEquals(0, bytes, "the peer received bytes of exchange " + e.getKey() + ", which ended " + e.getValue());
          }
        }
        String counts = notSent + " cannot have arrived, " + unknown + " may have, " + arrived + " did";
        System.out.println("FIRST WRITE " + by + ", " + threads + ": " + counts);
        assertTrue(notSent > 0 && arrived > 0, "not at the first write: " + notSent + " before it, " + arrived + " after it");
      }
    }
  }
}
