package caravan.rpc;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A peer on a loopback socket that writes whatever bytes a test gives it: one handler per
 * connection. It counts the connections it accepted and the request lines it read, keeps each
 * request head, and records when it saw the end of the client's stream.
 */
final class RawPeer implements AutoCloseable {
  /** What the peer does with one connection. */
  interface Handler {
    void handle(Socket socket, InputStream in, OutputStream out, RawPeer peer) throws Exception;
  }

  final AtomicInteger accepted = new AtomicInteger();
  final AtomicInteger requestLines = new AtomicInteger();
  final List<String> heads = new CopyOnWriteArrayList<>();
  final AtomicLong eofAt = new AtomicLong();
  final CountDownLatch gotRequest = new CountDownLatch(1);
  private final ServerSocket server;
  private volatile boolean closed;

  RawPeer(Handler handler) throws IOException {
    server = new ServerSocket(0, 50, InetAddress.getByName("127.0.0.1"));
    Thread acceptor = new Thread(() -> {
      while (!closed) {
        Socket socket;
        try {
          socket = server.accept();
        } catch (IOException e) {
          return;
        }
        accepted.incrementAndGet();
        Thread connection = new Thread(() -> {
          try (socket) {
            handler.handle(socket, socket.getInputStream(), socket.getOutputStream(), this);
          } catch (Exception e) {
            // the peer's own failure is not a result
          }
        }, "raw-peer-connection");
        connection.setDaemon(true);
        connection.start();
      }
    }, "raw-peer");
    acceptor.setDaemon(true);
    acceptor.start();
  }

  int port() {
    return server.getLocalPort();
  }

  String url() {
    return "http://127.0.0.1:" + port();
  }

  /** Reads one request head and its {@code Content-Length} body, and returns the body. */
  byte[] readRequest(InputStream in) throws IOException {
    ByteArrayOutputStream head = new ByteArrayOutputStream();
    int state = 0;
    while (state < 4) {
      int b = in.read();
      if (b < 0) {
        throw new IOException("end of stream in the request head");
      }
      head.write(b);
      if (b == '\r') {
        state = state == 0 || state == 2 ? state + 1 : 1;
      } else if (b == '\n' && (state == 1 || state == 3)) {
        state++;
      } else {
        state = 0;
      }
    }
    String text = head.toString(StandardCharsets.ISO_8859_1);
    if (text.startsWith("POST ") || text.startsWith("GET ")) {
      requestLines.incrementAndGet();
    }
    heads.add(text);
    int length = 0;
    for (String line : text.split("\r\n")) {
      if (line.toLowerCase(Locale.ROOT).startsWith("content-length:")) {
        length = Integer.parseInt(line.substring("content-length:".length()).trim());
      }
    }
    byte[] body = in.readNBytes(length);
    gotRequest.countDown();
    return body;
  }

  /** Reads to the end of the client's stream, and records when it came. */
  void awaitEnd(InputStream in) {
    try {
      while (in.read() >= 0) {
        // discarded
      }
    } catch (IOException e) {
      // a reset is an end too
    }
    eofAt.compareAndSet(0, System.nanoTime());
  }

  /** Reads the request and answers nothing until the client goes. */
  static Handler stall() {
    return (socket, in, out, peer) -> {
      peer.readRequest(in);
      peer.awaitEnd(in);
    };
  }

  /** Reads the request, writes {@code raw}, ends its side, and waits for the client to go. */
  static Handler reply(byte[] raw) {
    return (socket, in, out, peer) -> {
      peer.readRequest(in);
      out.write(raw);
      out.flush();
      socket.shutdownOutput();
      peer.awaitEnd(in);
    };
  }

  /** As {@link #reply(byte[])}, after {@code delayMs}. */
  static Handler replyAfter(long delayMs, byte[] raw) {
    return (socket, in, out, peer) -> {
      peer.readRequest(in);
      Thread.sleep(delayMs);
      out.write(raw);
      out.flush();
      socket.shutdownOutput();
      peer.awaitEnd(in);
    };
  }

  /** A whole {@code 200} answer with both Wire 2 headers. */
  static byte[] ok200(String body) {
    byte[] b = body.getBytes(StandardCharsets.UTF_8);
    String head = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: " + b.length + "\r\n\r\n";
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    out.writeBytes(head.getBytes(StandardCharsets.ISO_8859_1));
    out.writeBytes(b);
    return out.toByteArray();
  }

  @Override
  public void close() throws IOException {
    closed = true;
    server.close();
  }
}
