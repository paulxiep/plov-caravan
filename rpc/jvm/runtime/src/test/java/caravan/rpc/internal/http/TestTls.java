package caravan.rpc.internal.http;

import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;
import java.security.cert.Certificate;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import javax.net.ssl.KeyManagerFactory;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLServerSocket;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManagerFactory;

/**
 * TLS for the tests, made when they run (nothing binary is kept in the repository): a key and a
 * self-signed certificate for {@code localhost} made by the JDK's {@code keytool}, a server
 * context with them, and a client factory that trusts that one certificate.
 */
final class TestTls {
  private final SSLContext server;
  private final SSLSocketFactory trusting;

  private TestTls(SSLContext server, SSLSocketFactory trusting) {
    this.server = server;
    this.trusting = trusting;
  }

  static TestTls make() throws Exception {
    Path dir = Files.createTempDirectory("caravan-http-tls");
    Path store = dir.resolve("peer.p12");
    char[] password = UUID.randomUUID().toString().toCharArray();
    Path keytool = Path.of(System.getProperty("java.home"), "bin", "keytool");
    Process p =
        new ProcessBuilder(
                List.of(
                    keytool.toString(), "-genkeypair", "-alias", "peer", "-keyalg", "EC", "-groupname", "secp256r1",
                    "-dname", "CN=localhost", "-ext", "SAN=dns:localhost", "-validity", "2", "-storetype", "PKCS12",
                    "-keystore", store.toString(), "-storepass", new String(password), "-keypass", new String(password)))
            .redirectErrorStream(true)
            .redirectOutput(dir.resolve("keytool.log").toFile())
            .start();
    if (!p.waitFor(60, TimeUnit.SECONDS) || p.exitValue() != 0) {
      p.destroyForcibly();
      throw new IOException("keytool failed: " + Files.readString(dir.resolve("keytool.log"), StandardCharsets.UTF_8));
    }
    KeyStore keys = KeyStore.getInstance("PKCS12");
    try (InputStream in = Files.newInputStream(store)) {
      keys.load(in, password);
    }
    KeyManagerFactory kmf = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm());
    kmf.init(keys, password);
    SSLContext server = SSLContext.getInstance("TLS");
    server.init(kmf.getKeyManagers(), null, null);

    Certificate cert = keys.getCertificate("peer");
    KeyStore trust = KeyStore.getInstance("PKCS12");
    trust.load(null, null);
    trust.setCertificateEntry("peer", cert);
    TrustManagerFactory tmf = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
    tmf.init(trust);
    SSLContext client = SSLContext.getInstance("TLS");
    client.init(null, tmf.getTrustManagers(), null);

    for (File f : new File[] {store.toFile(), dir.resolve("keytool.log").toFile(), dir.toFile()}) {
      if (!f.delete()) {
        f.deleteOnExit();
      }
    }
    return new TestTls(server, client.getSocketFactory());
  }

  /** A TLS server socket on the IPv4 loopback address. */
  ServerSocket serverSocket(boolean smallReceiveBuffer) throws IOException {
    SSLServerSocket s = (SSLServerSocket) server.getServerSocketFactory().createServerSocket();
    if (smallReceiveBuffer) {
      s.setReceiveBufferSize(4096);
    }
    s.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 1024);
    return s;
  }

  /** A client factory that trusts the test certificate, and nothing else. */
  SSLSocketFactory trusting() {
    return trusting;
  }
}
