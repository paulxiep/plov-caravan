package caravan.rpc.internal.server;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * A caller over a plain socket, for what no well-behaved client does: it connects, sends what it
 * is told, and a reader thread records every byte and how and when the connection ended (end of
 * stream or reset), on {@link System#nanoTime()}.
 */
final class RawClient implements AutoCloseable {
  final long startNanos = System.nanoTime();
  volatile boolean refused;
  volatile long endedNanos = -1;
  volatile long firstAnswerNanos = -1;
  volatile String how = "open";
  private Socket socket;
  private volatile boolean ours;
  private final ByteArrayOutputStream got = new ByteArrayOutputStream();

  RawClient(int port) {
    this(port, 0);
  }

  /** {@code receiveBuffer} above 0 sets the socket's receive buffer, so a caller that reads nothing holds a writer back sooner. */
  RawClient(int port, int receiveBuffer) {
    try {
      socket = new Socket();
      if (receiveBuffer > 0) {
        socket.setReceiveBufferSize(receiveBuffer);
      }
      socket.connect(new InetSocketAddress(InetAddress.getLoopbackAddress(), port), 2000);
      socket.setTcpNoDelay(true);
    } catch (IOException e) {
      refused = true;
      endedNanos = System.nanoTime();
      how = "refused";
      return;
    }
  }

  /** Starts reading: everything that arrives is kept. */
  RawClient reading() {
    if (!refused) {
      Thread t = new Thread(this::readLoop, "raw-client-reader");
      t.setDaemon(true);
      t.start();
    }
    return this;
  }

  private void readLoop() {
    byte[] b = new byte[64 * 1024];
    try {
      InputStream in = socket.getInputStream();
      while (true) {
        int n = in.read(b);
        if (n < 0) {
          how = "EOF";
          endedNanos = System.nanoTime();
          return;
        }
        long now = System.nanoTime();
        // Under the same lock as the bytes: whoever sees an answer sees its time too.
        synchronized (got) {
          got.write(b, 0, n);
          if (firstAnswerNanos < 0 && !answers().isEmpty()) {
            firstAnswerNanos = now;
          }
        }
      }
    } catch (IOException e) {
      if (!ours) {
        how = "RST";
        endedNanos = System.nanoTime();
      }
    }
  }

  /** Sends {@code text} (ISO-8859-1); false when the connection refuses it. */
  boolean send(String text) {
    return send(text.getBytes(StandardCharsets.ISO_8859_1));
  }

  boolean send(byte[] bytes) {
    if (refused) {
      return false;
    }
    try {
      OutputStream out = socket.getOutputStream();
      out.write(bytes);
      out.flush();
      return true;
    } catch (IOException e) {
      return false;
    }
  }

  Socket socket() {
    return socket;
  }

  String text() {
    synchronized (got) {
      return got.toString(StandardCharsets.ISO_8859_1);
    }
  }

  int bytes() {
    synchronized (got) {
      return got.size();
    }
  }

  /** One whole answer: its status, head and body. */
  record Answer(int status, String head, String body) {
    boolean closes() {
      return head.toLowerCase(Locale.ROOT).contains("\r\nconnection: close");
    }
  }

  /** The whole answers received so far, interim {@code 1xx} ones included. */
  List<Answer> answers() {
    String t = text();
    List<Answer> out = new ArrayList<>();
    int at = 0;
    while (true) {
      int h = t.indexOf("\r\n\r\n", at);
      if (h < 0 || !t.startsWith("HTTP/1.1 ", at)) {
        return out;
      }
      String head = t.substring(at, h + 2);
      int status = Integer.parseInt(head.substring(9, 12));
      int length = 0;
      for (String line : head.split("\r\n")) {
        if (line.toLowerCase(Locale.ROOT).startsWith("content-length:")) {
          length = Integer.parseInt(line.substring(15).trim());
        }
      }
      if (t.length() < h + 4 + length) {
        return out;
      }
      out.add(new Answer(status, head, t.substring(h + 4, h + 4 + length)));
      at = h + 4 + length;
    }
  }

  /** The final answers (not {@code 1xx}). */
  List<Answer> finals() {
    List<Answer> out = new ArrayList<>();
    for (Answer a : answers()) {
      if (a.status() >= 200) {
        out.add(a);
      }
    }
    return out;
  }

  /** The status of the first final answer, or -1. */
  int status() {
    List<Answer> f = finals();
    return f.isEmpty() ? -1 : f.get(0).status();
  }

  /** "200", "503", "nothing", "refused", "partial(n b)". */
  String outcome() {
    if (refused) {
      return "refused";
    }
    if (bytes() == 0) {
      return "nothing";
    }
    List<Answer> f = finals();
    return f.isEmpty() ? "partial(" + bytes() + "b)" : String.valueOf(f.get(0).status());
  }

  /** Waits up to {@code ms} for a final answer or the end; the status, or -1. */
  int awaitAnswer(long ms) {
    Fixture.waitFor(() -> status() > 0 || endedNanos >= 0, ms);
    return status();
  }

  boolean awaitEnded(long ms) {
    return Fixture.waitFor(() -> endedNanos >= 0, ms);
  }

  @Override
  public void close() {
    ours = true;
    try {
      if (socket != null) {
        socket.close();
      }
    } catch (IOException ignored) {
      // closing a test socket
    }
  }
}
