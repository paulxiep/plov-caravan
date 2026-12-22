package conformance.driver;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;

/**
 * A caller that stalls: it sends the head of an authorized call that announces a body, then not one byte of it, and
 * measures how long the listener keeps the connection. The listener's default body stall is 30 seconds; the check
 * passes when the connection ends between {@code --min-ms} and {@code --max-ms} after the head, and a call made on a
 * new connection straight after is answered {@code 200}, so the stalled one held nothing up.
 *
 * <pre>
 * java conformance.driver.StalledBody --port N --token T --min-ms N --max-ms N
 * </pre>
 *
 * Exit status 0 when both hold, 1 when not, 2 for a bad command line.
 */
public final class StalledBody {
  private StalledBody() {}

  private static final String IDENTITY = "Conformance@1.2.0";

  public static void main(String[] args) throws Exception {
    int port = -1;
    String token = null;
    long minMs = -1;
    long maxMs = -1;
    for (int i = 0; i + 1 < args.length; i += 2) {
      switch (args[i]) {
        case "--port" -> port = Integer.parseInt(args[i + 1]);
        case "--token" -> token = args[i + 1];
        case "--min-ms" -> minMs = Long.parseLong(args[i + 1]);
        case "--max-ms" -> maxMs = Long.parseLong(args[i + 1]);
        default -> {
          System.err.println("unknown argument " + args[i]);
          System.exit(2);
        }
      }
    }
    if (port < 0 || token == null || minMs < 0 || maxMs < 0) {
      System.err.println("usage: StalledBody --port N --token T --min-ms N --max-ms N");
      System.exit(2);
    }
    long ended;
    String how;
    try (Socket socket = new Socket(InetAddress.getLoopbackAddress(), port)) {
      socket.setSoTimeout((int) maxMs + 5000);
      long start = System.nanoTime();
      OutputStream out = socket.getOutputStream();
      out.write(request(token, 11).getBytes(StandardCharsets.UTF_8));
      out.flush();
      try {
        InputStream in = socket.getInputStream();
        byte[] first = in.readNBytes(1);
        how = first.length == 0 ? "closed by the listener" : "answered, then ended: " + new String(first, StandardCharsets.UTF_8) + new String(in.readAllBytes(), StandardCharsets.UTF_8).lines().findFirst().orElse("");
      } catch (java.net.SocketTimeoutException e) {
        how = "still open at the end of the wait";
      } catch (IOException e) {
        how = "reset: " + e.getMessage();
      }
      ended = (System.nanoTime() - start) / 1_000_000;
    }
    System.out.println("stalled body: the connection ended after " + ended + " ms (" + how + "); bounds " + minMs + " to " + maxMs + " ms");
    boolean timely = ended >= minMs && ended <= maxMs && !how.startsWith("still open");
    String status = ping(port, token);
    System.out.println("stalled body: a call on a new connection afterwards: " + status);
    if (!timely || !status.startsWith("HTTP/1.1 200")) {
      System.out.println("FAIL: the stalled body was not ended within its bounds, or the listener was held up");
      System.exit(1);
    }
    System.out.println("OK: the stalled body ended at the listener's stall limit and the listener kept serving");
  }

  private static String request(String token, int length) {
    return "POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer " + token
        + "\r\nX-Caravan-Rpc-Interface: " + IDENTITY + "\r\nContent-Type: application/json\r\nContent-Length: " + length + "\r\n\r\n";
  }

  private static String ping(int port, String token) throws IOException {
    try (Socket socket = new Socket(InetAddress.getLoopbackAddress(), port)) {
      socket.setSoTimeout(10000);
      OutputStream out = socket.getOutputStream();
      out.write((request(token, 11) + "{\"args\":{}}").getBytes(StandardCharsets.UTF_8));
      out.flush();
      ByteArrayOutputStream head = new ByteArrayOutputStream();
      InputStream in = socket.getInputStream();
      for (int b = in.read(); b >= 0 && b != '\n'; b = in.read()) {
        head.write(b);
      }
      return head.toString(StandardCharsets.UTF_8).trim();
    }
  }
}
