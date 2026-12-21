package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;

import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;

/**
 * Every {@code call} vector with a peer fault through the SDK's own socket client: a raw peer on a
 * loopback socket writes each fault as the reference peer does ({@code conformance/peer}: the
 * status line, the headers it sets or leaves out, {@code Content-Length} as declared, {@code
 * Connection: close}), and the caller's outcome is compared with the vector. Each call makes one
 * connection and writes one request line, and a redirect's target is never reached.
 */
class PeerFaultsTest {
  private static String reason(int status) {
    switch (status) {
      case 200:
        return "OK";
      case 400:
        return "Bad Request";
      case 401:
        return "Unauthorized";
      case 404:
        return "Not Found";
      case 413:
        return "Request Entity Too Large";
      case 500:
        return "Internal Server Error";
      case 502:
        return "Bad Gateway";
      case 503:
        return "Service Unavailable";
      default:
        return "Status";
    }
  }

  /** What the reference peer writes for {@code fault}; {@code redirectUrl} stands for its {@code {redirect_url}}. */
  static byte[] faultBytes(JsonValue.ObjectValue fault, String redirectUrl) {
    String type = Repository.string(fault, "type");
    int status = (int) WireVectors.number(fault, "status", 0);
    StringBuilder head = new StringBuilder();
    byte[] body;
    switch (type) {
      case "http_error":
        // encoding/json writes a map's keys sorted, and a newline after the value.
        body = ("{\"error\":{\"code\":" + JsonStrings.quote(Repository.string(fault, "code")) + ",\"message\":"
            + JsonStrings.quote(Repository.string(fault, "message")) + "},\"ok\":false}\n").getBytes(StandardCharsets.UTF_8);
        head.append("HTTP/1.1 ").append(status).append(' ').append(reason(status)).append("\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\n");
        head.append("Content-Length: ").append(body.length).append("\r\nConnection: close\r\n\r\n");
        break;
      case "malformed_json":
        body = "{not valid json".getBytes(StandardCharsets.UTF_8);
        head.append("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: 15\r\nConnection: close\r\n\r\n");
        break;
      case "redirect": {
        status = status == 0 ? 307 : status;
        body = new byte[0];
        head.append("HTTP/1.1 ").append(status).append(" Redirect\r\n");
        String location = Repository.string(fault, "location");
        if (location != null && !location.isEmpty()) {
          head.append("Location: ").append(location.replace("{redirect_url}", redirectUrl)).append("\r\n");
        }
        head.append("X-Caravan-Rpc-Version: 2\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
        break;
      }
      case "hang_ms":
        body = "{\"ok\":true,\"result\":\"late\"}".getBytes(StandardCharsets.UTF_8);
        head.append("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nContent-Length: ").append(body.length)
            .append("\r\nConnection: close\r\n\r\n");
        break;
      case "raw_response": {
        status = status == 0 ? 200 : status;
        String base64 = Repository.string(fault, "raw_body_base64");
        String raw = Repository.string(fault, "raw_body");
        body = base64 != null ? Base64.getDecoder().decode(base64) : (raw == null ? "" : raw).getBytes(StandardCharsets.UTF_8);
        boolean omitType = false;
        boolean omitVersion = false;
        JsonValue omit = fault.members().get("omit_headers");
        if (omit instanceof JsonValue.ArrayValue) {
          for (JsonValue name : ((JsonValue.ArrayValue) omit).items()) {
            String text = ((JsonValue.StringValue) name).value();
            omitType |= text.equalsIgnoreCase("Content-Type");
            omitVersion |= text.equalsIgnoreCase("X-Caravan-Rpc-Version");
          }
        }
        List<String[]> extra = new ArrayList<>();
        JsonValue given = fault.members().get("headers");
        if (given instanceof JsonValue.ArrayValue) {
          for (JsonValue item : ((JsonValue.ArrayValue) given).items()) {
            JsonValue.ObjectValue field = (JsonValue.ObjectValue) item;
            extra.add(new String[] {Repository.string(field, "name"), Repository.string(field, "value")});
          }
        }
        boolean overrideType = extra.stream().anyMatch(e -> e[0].equalsIgnoreCase("Content-Type"));
        boolean overrideVersion = extra.stream().anyMatch(e -> e[0].equalsIgnoreCase("X-Caravan-Rpc-Version"));
        head.append("HTTP/1.1 ").append(status).append(' ').append(reason(status)).append("\r\n");
        if (!omitType && !overrideType) {
          head.append("Content-Type: application/json\r\n");
        }
        if (!omitVersion && !overrideVersion) {
          head.append("X-Caravan-Rpc-Version: 2\r\n");
        }
        for (String[] e : extra) {
          head.append(e[0]).append(": ").append(e[1]).append("\r\n");
        }
        String location = Repository.string(fault, "location");
        if (location != null && !location.isEmpty()) {
          head.append("Location: ").append(location.replace("{redirect_url}", redirectUrl)).append("\r\n");
        }
        long declared = WireVectors.number(fault, "declared_content_length", body.length);
        head.append("Content-Length: ").append(declared).append("\r\nConnection: close\r\n\r\n");
        break;
      }
      default:
        throw new AssertionError("a peer fault of an unknown type: " + type);
    }
    // A header value is written as its UTF-8 bytes, as Go's Fprintf writes a string.
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    out.writeBytes(head.toString().getBytes(StandardCharsets.UTF_8));
    out.writeBytes(body);
    return out.toByteArray();
  }

  @org.junit.jupiter.api.Test
  void peerFaultVectorsThroughTheSocketClient() throws Exception {
    int ran = 0;
    List<String> failures = new ArrayList<>();
    for (JsonValue.ObjectValue vector : WireVectors.ofKind("call")) {
      JsonValue.ObjectValue fault = WireVectors.object(vector, "peer_fault");
      if (fault == null) {
        continue;
      }
      ran++;
      String id = Repository.string(vector, "id");
      try (RawPeer target = new RawPeer(RawPeer.stall())) {
        byte[] bytes = faultBytes(fault, target.url() + "/elsewhere");
        RawPeer.Handler handler = "hang_ms".equals(Repository.string(fault, "type"))
            ? RawPeer.replyAfter(WireVectors.number(fault, "ms", 0), bytes)
            : RawPeer.reply(bytes);
        try (RawPeer peer = new RawPeer(handler)) {
          String token = vector.members().containsKey("token") ? Repository.string(vector, "token") : WireVectors.SHARED_TOKEN;
          long timeout = WireVectors.number(vector, "timeout_ms", 0);
          ClientOptions options = ClientOptions.defaults().withUrl(peer.url()).withToken(token).withTimeout(Duration.ofMillis(timeout > 0 ? timeout : 10_000));
          Conformance client = Caravan.inProcess().client(Conformance.WAGON, options);
          MethodCodec method = Conformance.WAGON.codec.method(Repository.string(vector, "method"));
          WireVectors.Observed observed;
          Throwable failure = null;
          try {
            Object result = method.call(client, CallContext.background(), WireVectors.callArgs(method, vector)).get(20, TimeUnit.SECONDS);
            observed = WireVectors.Observed.ok(WireVectors.parse(method.encodeResult(result)));
          } catch (ExecutionException e) {
            failure = e.getCause();
            observed = WireVectors.error(Conformance.WAGON, failure);
          }
          String mismatch = WireVectors.mismatch(vector, observed, method);
          Thread.sleep(20);
          if (peer.accepted.get() != 1 || peer.requestLines.get() != 1 || target.accepted.get() != 0) {
            mismatch = (mismatch == null ? "" : mismatch + "; ") + "connections=" + peer.accepted.get() + " requestLines=" + peer.requestLines.get()
                + " atTheRedirectTarget=" + target.accepted.get();
          }
          if (failure != null && !"remote".equals(observed.category()) && observed.message().length() > 512 + 200) {
            mismatch = (mismatch == null ? "" : mismatch + "; ") + "a message of " + observed.message().length() + " characters";
          }
          if (mismatch != null) {
            failures.add(id + ": " + mismatch);
          }
        }
      }
    }
    System.out.println("wire vectors: call with a peer fault, through the socket client, " + (ran - failures.size()) + " of " + ran + " passed");
    assertEquals(List.of(), failures);
    assertEquals(91, ran);
  }
}
