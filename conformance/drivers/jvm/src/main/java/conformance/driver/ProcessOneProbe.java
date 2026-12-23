package conformance.driver;

import java.io.IOException;
import java.net.Socket;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;

/**
 * What {@code conformance/jvm-process-one.sh} runs inside a container whose process 1 is a JVM, beside it and in its
 * network ({@code docker exec}):
 *
 * <pre>
 * ready PORT          waits until health answers 200 (prints READY), at most 30 s (prints NEVER-READY, exit 1)
 * drained PORT        waits until health answers 503, the draining state (prints DRAINED), at most 30 s
 *                     (prints NEVER-DRAINED, exit 1)
 * held PORT TOKEN     sends the held call, async_echo with the text "held", which the start-up fixture answers
 *                     when it is told to; prints HELD and the answer's status, or HELD none when the connection
 *                     ended first. A second connection that sends only part of a head stays open beside it: the
 *                     server gives such a connection one second at the end of its drain, so its process, and
 *                     with it this one, is still there when the answer is printed
 * refused PORT        waits until a connection to the port is refused, the listener being closed (prints
 *                     REFUSED), at most 30 s (prints NEVER-REFUSED, exit 1)
 * sleep               prints SLEEPING, then does nothing for a minute: a process that owns no signal when it is
 *                     started with -Xrs
 * </pre>
 */
public final class ProcessOneProbe {
  private static final Duration LIMIT = Duration.ofSeconds(30);

  private ProcessOneProbe() {}

  public static void main(String[] argv) throws Exception {
    if (argv[0].equals("sleep")) {
      System.out.println("SLEEPING");
      System.out.flush();
      Thread.sleep(60_000);
      return;
    }
    HttpClient http = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).build();
    String base = "http://127.0.0.1:" + argv[1];
    switch (argv[0]) {
      case "ready":
        awaitHealth(http, base, 200, "READY", "NEVER-READY");
        break;
      case "drained":
        awaitHealth(http, base, 503, "DRAINED", "NEVER-DRAINED");
        break;
      case "held":
        held(http, Integer.parseInt(argv[1]), base, argv[2]);
        break;
      case "refused":
        refused(Integer.parseInt(argv[1]));
        break;
      default:
        System.err.println("usage: ProcessOneProbe ready|drained|refused PORT | held PORT TOKEN | sleep");
        System.exit(64);
    }
  }

  private static void awaitHealth(HttpClient http, String base, int status, String reached, String never) throws Exception {
    HttpRequest health = HttpRequest.newBuilder(URI.create(base + "/_caravan/health")).GET().build();
    long until = System.nanoTime() + LIMIT.toNanos();
    while (System.nanoTime() < until) {
      try {
        if (http.send(health, HttpResponse.BodyHandlers.discarding()).statusCode() == status) {
          System.out.println(reached);
          return;
        }
      } catch (IOException e) {
        // not listening yet
      }
      Thread.sleep(20);
    }
    System.out.println(never);
    System.exit(1);
  }

  private static void refused(int port) throws Exception {
    long until = System.nanoTime() + LIMIT.toNanos();
    while (System.nanoTime() < until) {
      try {
        new Socket("127.0.0.1", port).close();
        Thread.sleep(20);
      } catch (IOException e) {
        System.out.println("REFUSED");
        return;
      }
    }
    System.out.println("NEVER-REFUSED");
    System.exit(1);
  }

  private static void held(HttpClient http, int port, String base, String token) throws Exception {
    HttpRequest call = HttpRequest.newBuilder(URI.create(base + "/_caravan/rpc/Conformance/async_echo"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Conformance@1.2.0")
        .header("Authorization", "Bearer " + token)
        .POST(HttpRequest.BodyPublishers.ofString("{\"args\":{\"text\":\"held\"}}"))
        .build();
    try (Socket partOfAHead = new Socket("127.0.0.1", port)) {
      partOfAHead.getOutputStream().write("GET /_caravan/health HTTP/1.1\r\n".getBytes(StandardCharsets.US_ASCII));
      HttpResponse<String> answer = http.send(call, HttpResponse.BodyHandlers.ofString());
      System.out.println("HELD " + answer.statusCode() + " " + answer.body());
    } catch (IOException e) {
      System.out.println("HELD none " + e);
    }
  }
}
