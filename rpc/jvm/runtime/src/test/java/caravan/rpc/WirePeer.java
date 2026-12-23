package caravan.rpc;

import caravan.rpc.internal.dispatch.Dispatcher;
import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import javax.net.ssl.KeyManagerFactory;
import javax.net.ssl.SSLContext;

/**
 * A peer on a real socket that counts what reaches it: the connections it accepted and the request
 * lines it read. It answers each request with the dispatcher it is given, as an HTTP/1.1 server
 * would ({@code Content-Length}, {@code Connection: close}), or reads the request and closes
 * without answering (a dropped reply). A TLS peer has a certificate made when the test runs, which
 * no client trusts.
 */
final class WirePeer implements AutoCloseable {
  private final ServerSocket server;
  private final Dispatcher dispatcher;
  private final boolean drop;
  final AtomicInteger accepted = new AtomicInteger();
  final AtomicInteger requestLines = new AtomicInteger();

  private WirePeer(ServerSocket server, Dispatcher dispatcher, boolean drop) {
    this.server = server;
    this.dispatcher = dispatcher;
    this.drop = drop;
    Thread loop = new Thread(this::accept, "wire-peer-" + server.getLocalPort());
    loop.setDaemon(true);
    loop.start();
  }

  /** A plain peer on the IPv4 loopback address answering with {@code dispatcher}, or dropping every reply when it is null. */
  static WirePeer plain(Dispatcher dispatcher) throws IOException {
    ServerSocket socket = new ServerSocket();
    socket.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 64);
    return new WirePeer(socket, dispatcher, dispatcher == null);
  }

  /** A TLS peer with a self-signed certificate for {@code localhost}, made now by the JDK's keytool. */
  static WirePeer untrustedTls() throws Exception {
    Path dir = Files.createTempDirectory("caravan-rpc-tls");
    Path store = dir.resolve("peer.keystore");
    String password = UUID.randomUUID().toString();
    Path keytool = Path.of(System.getProperty("java.home"), "bin", "keytool");
    Process made = new ProcessBuilder(List.of(keytool.toString(), "-genkeypair", "-alias", "peer", "-keyalg", "EC", "-groupname", "secp256r1", "-dname",
        "CN=localhost", "-validity", "2", "-storetype", "PKCS12", "-keystore", store.toString(), "-storepass", password, "-keypass", password))
        .redirectErrorStream(true).redirectOutput(dir.resolve("keytool.log").toFile()).start();
    if (!made.waitFor(60, TimeUnit.SECONDS) || made.exitValue() != 0) {
      made.destroyForcibly();
      throw new IOException("keytool failed: " + Files.readString(dir.resolve("keytool.log"), StandardCharsets.UTF_8));
    }
    KeyStore keys = KeyStore.getInstance("PKCS12");
    try (InputStream in = Files.newInputStream(store)) {
      keys.load(in, password.toCharArray());
    }
    Files.delete(store);
    Files.delete(dir.resolve("keytool.log"));
    Files.delete(dir);
    KeyManagerFactory managers = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm());
    managers.init(keys, password.toCharArray());
    SSLContext context = SSLContext.getInstance("TLS");
    context.init(managers.getKeyManagers(), null, null);
    ServerSocket socket = context.getServerSocketFactory().createServerSocket();
    socket.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 64);
    return new WirePeer(socket, null, true);
  }

  int port() {
    return server.getLocalPort();
  }

  private void accept() {
    while (!server.isClosed()) {
      Socket socket;
      try {
        socket = server.accept();
      } catch (IOException e) {
        return;
      }
      accepted.incrementAndGet();
      Thread connection = new Thread(() -> serve(socket), "wire-peer-connection");
      connection.setDaemon(true);
      connection.start();
    }
  }

  private void serve(Socket socket) {
    try (Socket s = socket) {
      s.setSoTimeout(10_000);
      InputStream in = new BufferedInputStream(s.getInputStream());
      String requestLine = line(in);
      if (requestLine == null || requestLine.isEmpty()) {
        return;
      }
      requestLines.incrementAndGet();
      String[] parts = requestLine.split(" ");
      List<Dispatcher.Header> headers = new ArrayList<>();
      int length = 0;
      for (String field = line(in); field != null && !field.isEmpty(); field = line(in)) {
        int colon = field.indexOf(':');
        String name = field.substring(0, colon);
        String value = field.substring(colon + 1).strip();
        headers.add(new Dispatcher.Header(name, value));
        if (name.toLowerCase(Locale.ROOT).equals("content-length")) {
          length = Integer.parseInt(value);
        }
      }
      byte[] body = in.readNBytes(length);
      if (drop) {
        return;
      }
      Dispatcher.Response response = dispatcher.dispatch(new Dispatcher.Head(parts[0], parts[1], headers, Dispatcher.Framing.length(length)),
          limit -> body.length > limit ? null : body).join();
      StringBuilder head = new StringBuilder("HTTP/1.1 " + response.status() + " Status\r\n");
      for (Dispatcher.Header header : response.headers()) {
        head.append(header.name()).append(": ").append(header.value()).append("\r\n");
      }
      head.append("Content-Length: ").append(response.body().length).append("\r\nConnection: close\r\n\r\n");
      OutputStream out = s.getOutputStream();
      out.write(head.toString().getBytes(StandardCharsets.ISO_8859_1));
      out.write(response.body());
      out.flush();
    } catch (IOException | RuntimeException e) {
      // A connection the client ended, or a TLS handshake it refused: counted already.
    }
  }

  private static String line(InputStream in) throws IOException {
    ByteArrayOutputStream bytes = new ByteArrayOutputStream();
    int c;
    while ((c = in.read()) >= 0) {
      if (c == '\n') {
        String text = bytes.toString(StandardCharsets.ISO_8859_1);
        return text.endsWith("\r") ? text.substring(0, text.length() - 1) : text;
      }
      bytes.write(c);
    }
    return bytes.size() == 0 ? null : bytes.toString(StandardCharsets.ISO_8859_1);
  }

  @Override
  public void close() throws IOException {
    server.close();
  }
}
