package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.net.InetSocketAddress;
import java.net.Socket;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * Connections that send nothing cost a connection each and never a worker: a flood of them does not
 * stop a valid call, and at the connection cap the oldest of them makes room for the next.
 */
class ListenerConnectionsTest {
  private final Fixture fixture = new Fixture();

  @AfterEach
  void nothingWasReported() {
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  @Test
  void aThousandSilentSocketsDoNotStopAValidCallAtTheDefaultLimits() throws Exception {
    ListenerLimits limits = ListenerLimits.defaults();
    int count = 1024;
    List<Socket> silent = new ArrayList<>();
    try (Listener l = fixture.listen(limits)) {
      InetSocketAddress to = new InetSocketAddress(l.address().getAddress(), l.address().getPort());
      for (int i = 0; i < count; i++) {
        Socket s = new Socket();
        s.connect(to, 5000);
        silent.add(s);
      }
      int open = Math.min(count, limits.maxConnections());
      assertTrue(Fixture.waitFor(() -> l.acceptedCount() == count && l.connectionCount() == open, 10_000), "accepted=" + l.acceptedCount() + " " + Fixture.state(l));
      assertEquals(0, l.workersBusy(), "a connection that sent nothing holds no worker");
      try (RawClient valid = new RawClient(l.address().getPort()).reading()) {
        long t0 = System.nanoTime();
        valid.send(Fixture.ping(Fixture.TOKEN));
        int status = valid.awaitAnswer(5000);
        long answered = Fixture.ms(t0, valid.firstAnswerNanos);
        assertEquals(200, status, valid.text());
        Timing.prompt("connections.silent-flood.answered", answered, "silent=" + count + " maxConnections=" + limits.maxConnections() + " workers="
            + limits.workers() + " virtual=" + ServerThreads.virtualConnections() + " " + Fixture.state(l));
      }
    } finally {
      for (Socket s : silent) {
        s.close();
      }
    }
  }

  @Test
  void atTheCapTheOldestConnectionThatSentNothingMakesRoom() throws Exception {
    ListenerLimits limits = Fixture.PROBE.withHead(ListenerLimits.HEAD).withMaxConnections(2);
    try (Listener l = fixture.listen(limits); RawClient oldest = new RawClient(l.address().getPort()).reading()) {
      assertTrue(Fixture.waitFor(() -> l.connectionCount() == 1, 1000), Fixture.state(l));
      try (RawClient newer = new RawClient(l.address().getPort()).reading()) {
        assertTrue(Fixture.waitFor(() -> l.connectionCount() == 2, 1000), Fixture.state(l));
        try (RawClient next = new RawClient(l.address().getPort()).reading()) {
          long t0 = System.nanoTime();
          next.send(Fixture.ping(Fixture.TOKEN));
          assertEquals(200, next.awaitAnswer(2000), next.text());
          oldest.awaitEnded(1000);
          Timing.prompt("connections.cap.next-answered", Fixture.ms(t0, next.firstAnswerNanos), "maxConnections=2 headMs=60000 " + Fixture.state(l));
          Timing.prompt("connections.cap.oldest-closed", Fixture.ms(next.startNanos, oldest.endedNanos), "oldest=" + oldest.how + " newer=" + newer.how);
          assertEquals("EOF", oldest.how);
          assertTrue(newer.endedNanos < 0, "the newer silent connection keeps its place");
        }
      }
    }
  }

  @Test
  void atTheCapWithARequestInProgressOnEveryConnectionTheNextIsClosedUnanswered() throws Exception {
    ListenerLimits limits = Fixture.PROBE.withHead(ListenerLimits.HEAD).withMaxConnections(2);
    String ping = Fixture.ping(Fixture.TOKEN);
    try (Listener l = fixture.listen(limits); RawClient a = new RawClient(l.address().getPort()).reading();
        RawClient b = new RawClient(l.address().getPort()).reading()) {
      a.send(ping.substring(0, 10));
      b.send(ping.substring(0, 10));
      assertTrue(Fixture.waitFor(() -> l.countIn(Connection.Phase.HEAD) == 2, 1000), Fixture.state(l));
      try (RawClient next = new RawClient(l.address().getPort()).reading()) {
        next.awaitEnded(1000);
        Timing.prompt("connections.cap.in-progress.next-closed", Fixture.ms(next.startNanos, next.endedNanos), "maxConnections=2 next=" + next.how
            + " bytesToNext=" + next.bytes() + " " + Fixture.state(l));
        assertEquals(0, next.bytes(), "closed unanswered");
        assertTrue(a.endedNanos < 0 && b.endedNanos < 0, "the requests in progress keep their connections");
      }
      // The requests in progress complete; a connection idle after its answer then makes room.
      a.send(ping.substring(10));
      b.send(ping.substring(10));
      assertEquals(200, a.awaitAnswer(2000), a.text());
      assertEquals(200, b.awaitAnswer(2000), b.text());
      assertTrue(Fixture.waitFor(() -> l.countIn(Connection.Phase.IDLE) == 2, 1000), Fixture.state(l));
      try (RawClient later = new RawClient(l.address().getPort()).reading()) {
        later.send(ping);
        assertEquals(200, later.awaitAnswer(2000), later.text());
        a.awaitEnded(1000);
        System.out.println("PASS connections.cap.idle-makes-room later=200 a=" + a.how + " b=" + (b.endedNanos < 0 ? "open" : b.how) + " " + Fixture.state(l));
        assertEquals("EOF", a.how);
        assertTrue(b.endedNanos < 0, "only the oldest idle connection is closed");
      }
    }
  }
}
