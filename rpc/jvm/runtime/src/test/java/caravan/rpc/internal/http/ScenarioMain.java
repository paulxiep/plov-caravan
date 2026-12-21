package caravan.rpc.internal.http;

import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.ProxySelector;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.util.List;

/**
 * Every scenario in a JVM of its own, as a program: {@code ScenarioMain clean} or {@code
 * ScenarioMain hostile}. It needs only the runtime and the test classes, so it runs against the
 * packaged jar as well as the build's classes. Exit status 0 when every scenario passes.
 *
 * <p>{@code clean} checks that no JDK HTTP property is set. {@code hostile} expects a JVM started
 * with {@link #OPTIONS} (the JDK's HTTP retry, keep-alive and redirect properties, and HTTP
 * proxies); both JDK clients ({@code java.net.http.HttpClient} and {@code HttpURLConnection}) send
 * a {@code POST} while they are in force; the all-method retry property is then cleared (which, as
 * the JDK reads it once, changes nothing for those clients), and the JVM's default proxy selector
 * is replaced by one that sends every plain socket to a SOCKS proxy on a dead port (the JDK's own
 * selector never proxies a loopback address). Then every scenario runs.
 */
final class ScenarioMain {
  /** The JDK HTTP properties a clean JVM does not have. */
  static final List<String> RETRY_KEYS =
      List.of("jdk.httpclient.enableAllMethodRetry", "sun.net.http.retryPost", "http.keepAlive", "jdk.httpclient.redirects.retrylimit", "http.maxRedirects");

  /** The options a hostile JVM is started with. */
  static final List<String> OPTIONS =
      List.of(
          "-Djdk.httpclient.enableAllMethodRetry=true",
          "-Dsun.net.http.retryPost=true",
          "-Dhttp.keepAlive=true",
          "-Dhttp.maxConnections=100",
          "-Djdk.httpclient.redirects.retrylimit=20",
          "-Dhttp.maxRedirects=50",
          "-Dhttp.proxyHost=127.0.0.1",
          "-Dhttp.proxyPort=9",
          "-Dhttps.proxyHost=127.0.0.1",
          "-Dhttps.proxyPort=9");

  private ScenarioMain() {}

  public static void main(String[] args) throws Exception {
    String state = args.length > 0 ? args[0] : "hostile";
    String where = ScenarioMain.class.getProtectionDomain().getCodeSource() == null ? "?" : "tests from " + ScenarioMain.class.getProtectionDomain().getCodeSource().getLocation();
    String runtime = HttpTransport.class.getProtectionDomain().getCodeSource() == null ? "?" : HttpTransport.class.getProtectionDomain().getCodeSource().getLocation().toString();
    if (state.equals("clean")) {
      for (String key : RETRY_KEYS) {
        if (System.getProperty(key) != null) {
          throw new IllegalStateException(key + " is set: this is not a clean JVM");
        }
      }
      System.out.println("STATE clean java.runtime.version=" + System.getProperty("java.runtime.version") + " runtime=" + runtime + " " + where);
    } else if (state.equals("hostile")) {
      String warm = warm();
      String cleared = System.clearProperty("jdk.httpclient.enableAllMethodRetry");
      Scenarios.DeadSocksSelector selector = new Scenarios.DeadSocksSelector();
      ProxySelector.setDefault(selector);
      System.out.println(
          "STATE hostile java.runtime.version=" + System.getProperty("java.runtime.version") + " " + warm + " clearedAllMethodRetry=" + cleared
              + " sun.net.http.retryPost=" + System.getProperty("sun.net.http.retryPost") + " http.keepAlive=" + System.getProperty("http.keepAlive")
              + " http.proxyHost=" + System.getProperty("http.proxyHost") + " defaultProxySelector=deadSocks:127.0.0.1:" + selector.port()
              + " runtime=" + runtime + " " + where);
    } else {
      throw new IllegalArgumentException("usage: ScenarioMain clean|hostile");
    }
    Env env = new Env(state);
    int failed = 0;
    for (Scenarios.Scenario s : Scenarios.all()) {
      try {
        System.out.println(Scenarios.line(env, s.name(), true, s.body().run(env)));
      } catch (Throwable t) {
        failed++;
        System.out.println(Scenarios.line(env, s.name(), false, String.valueOf(t)));
      }
      System.out.flush();
    }
    System.out.println("SUMMARY state=" + state + " jdk=" + Runtime.version().feature() + " scenarios=" + Scenarios.all().size() + " failed=" + failed);
    System.out.flush();
    System.exit(failed == 0 ? 0 : 1);
  }

  /** One POST from each JDK client while the retry properties are in force. */
  private static String warm() throws Exception {
    FaultPeer.Script keepAlive =
        c -> {
          while (c.request() != null) {
            c.send(Scenarios.reply(200, "OK", "", Scenarios.OK));
          }
        };
    try (FaultPeer p = FaultPeer.start(keepAlive)) {
      URI uri = p.uri().resolve("/warm");
      HttpClient client = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).build();
      HttpResponse<String> r =
          client.send(HttpRequest.newBuilder(uri).POST(HttpRequest.BodyPublishers.ofString("{}")).build(), HttpResponse.BodyHandlers.ofString());
      HttpURLConnection u = (HttpURLConnection) uri.toURL().openConnection();
      u.setRequestMethod("POST");
      u.setDoOutput(true);
      try (OutputStream o = u.getOutputStream()) {
        o.write("{}".getBytes(StandardCharsets.UTF_8));
      }
      int status = u.getResponseCode();
      try (InputStream in = u.getInputStream()) {
        in.readAllBytes();
      }
      return "warmUp=HttpClient:" + r.statusCode() + ",HttpURLConnection:" + status;
    }
  }
}
