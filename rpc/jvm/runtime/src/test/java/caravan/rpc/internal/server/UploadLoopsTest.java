package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.OutputStream;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/**
 * The upload loops: 30 callers each announce a 4 MiB body with a wrong token, with and without
 * {@code Expect: 100-continue}; every one must read the whole {@code 401}, not a reset. Without
 * {@code Expect} each writes its whole body as it reads; with it each waits. The listener sends no
 * {@code 100 Continue} to a request it refuses; on the mount the host sends its own, and the count
 * is printed.
 */
class UploadLoopsTest {
  private static final int BODY = 4 << 20;
  private static final int CALLERS = 30;

  private final Fixture fixture = new Fixture();

  /** One refused upload; returns {status, interim 100s seen}. */
  private static int[] upload(int port, boolean expect) throws Exception {
    try (RawClient c = new RawClient(port).reading()) {
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/echo_bytes", "wrong", Fixture.IDENTITY,
          "Content-Length: " + BODY + "\r\n" + (expect ? "Expect: 100-continue\r\n" : "")));
      AtomicLong written = new AtomicLong();
      Thread writer = null;
      if (!expect) {
        writer = new Thread(() -> {
          try {
            OutputStream out = c.socket().getOutputStream();
            byte[] piece = Fixture.zeros(64 * 1024);
            for (int i = 0; i < BODY / piece.length; i++) {
              out.write(piece);
              written.addAndGet(piece.length);
            }
            out.flush();
          } catch (Exception stopped) {
            // the server closed its end: the caller stops writing
          }
        }, "upload-writer");
        writer.setDaemon(true);
        writer.start();
      }
      int status = c.awaitAnswer(5000);
      if (writer != null) {
        writer.join(3000);
      }
      int interim = 0;
      for (RawClient.Answer a : c.answers()) {
        if (a.status() == 100) {
          interim++;
        }
      }
      return new int[] {status, interim};
    }
  }

  private static void loops(String where, int port, boolean countContinue) throws Exception {
    for (boolean expect : new boolean[] {false, true}) {
      int read401 = 0;
      int continues = 0;
      long t0 = System.nanoTime();
      for (int i = 0; i < CALLERS; i++) {
        int[] r = upload(port, expect);
        if (r[0] == 401) {
          read401++;
        }
        continues += r[1];
      }
      System.out.println("RESULT case=upload-loop where=" + where + " jdk=" + Fixture.jdk() + " expect=" + expect + " read401=" + read401 + "/" + CALLERS
          + " sent100=" + continues + " elapsedMs=" + Fixture.since(t0));
      assertEquals(CALLERS, read401, where + " expect=" + expect);
      if (countContinue) {
        assertEquals(0, continues, where + ": no 100 Continue to a refused request");
      }
    }
  }

  @Test
  void everyRefusedUploadReadsItsAnswerOnTheListener() throws Exception {
    try (Listener l = fixture.listen(ListenerLimits.defaults())) {
      loops("listener", l.address().getPort(), true);
    }
    assertEquals(0, fixture.provider.runs.get());
  }

  @Test
  void everyRefusedUploadReadsItsAnswerOnTheMount() throws Exception {
    try (Host host = new Host(fixture)) {
      loops("mount", host.port(), false);
    }
    assertEquals(0, fixture.provider.runs.get());
  }
}
