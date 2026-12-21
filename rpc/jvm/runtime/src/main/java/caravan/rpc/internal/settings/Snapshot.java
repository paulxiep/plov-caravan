package caravan.rpc.internal.settings;

import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * What the resolver decides from one set of inputs ({@code wire/startup-v2.md} §4.4): the role,
 * what is served and where, the authentication, the body limit, and how each known wagon and
 * each explicit client reaches its callee. It holds names only, never the value of a token.
 *
 * @param bind where a standalone listener binds, or null when nothing is bound
 * @param auth the authentication of what is served, or null when nothing is
 * @param maxBodyBytes the body limit of what is served, or null when nothing is
 * @param callees how this process's plain client of each known wagon reaches it, by interface
 * @param clients how each explicit client reaches its callee, by interface
 */
public record Snapshot(Role role, List<String> served, Bind bind, Auth auth, BodyLimit maxBodyBytes, Map<String, Callee> callees,
    Map<String, Callee> clients) {
  public Snapshot {
    served = List.copyOf(served);
    callees = Map.copyOf(callees);
    clients = Map.copyOf(clients);
  }

  /** {@code kind} is {@code none}, {@code serve} or {@code main+serve}. */
  public record Role(String kind, List<String> interfaces) {
    public Role {
      interfaces = List.copyOf(interfaces);
    }
  }

  /** {@code from} is {@code PORT}, {@code CARAVAN_RPC_BIND_ADDR}, {@code default} or {@code explicit}; an IPv6 host keeps its brackets. */
  public record Bind(String host, int port, String from) {}

  /**
   * {@code mode} is {@code bearer}, {@code none} or {@code provider}; {@code from} is {@code
   * CARAVAN_RPC_AUTH} or {@code default}; {@code served} names, for each served interface, the
   * setting its token comes from (empty unless the mode is {@code bearer}).
   */
  public record Auth(String mode, String from, Map<String, String> served) {
    public Auth {
      served = Map.copyOf(served);
    }
  }

  /** {@code from} is {@code CARAVAN_RPC_MAX_BODY_BYTES}, {@code default} or {@code explicit}. */
  public record BodyLimit(long value, String from) {}

  /** Where a caller's credential comes from: the explicit argument, or a setting by name. */
  public sealed interface TokenSource {
    /** The {@code token} argument in code. */
    record Explicit() implements TokenSource {}

    /** The setting {@code name}. */
    record Setting(String name) implements TokenSource {}
  }

  /** How a client reaches its callee. */
  public sealed interface Callee {
    /** In this process: {@code reason} is {@code self}, {@code inproc} or {@code unset}. */
    record Local(String reason) implements Callee {}

    /** Over the wire: {@code token} is null when no credential is sent. */
    record Http(String url, String urlFrom, TokenSource token, long timeoutMs) implements Callee {}

    /** At a function address, whose requests the platform signs. */
    record Function(String url, String urlFrom, long timeoutMs) implements Callee {}
  }

  // ----- the JSON form the vectors compare -----

  /** The snapshot as the shared vectors write it: maps sorted by name, a setting called {@code explicit} written {@code setting:explicit}. */
  public JsonValue toJson() {
    Map<String, JsonValue> out = new LinkedHashMap<>();
    Map<String, JsonValue> roleJson = new LinkedHashMap<>();
    roleJson.put("kind", text(role.kind()));
    roleJson.put("interfaces", texts(role.interfaces()));
    out.put("role", new JsonValue.ObjectValue(roleJson));
    out.put("served", texts(served));
    if (bind == null) {
      out.put("bind", JsonValue.NullValue.NULL);
    } else {
      Map<String, JsonValue> b = new LinkedHashMap<>();
      b.put("address", text(bind.host() + ":" + bind.port()));
      b.put("from", text(bind.from()));
      out.put("bind", new JsonValue.ObjectValue(b));
    }
    if (auth == null) {
      out.put("auth", JsonValue.NullValue.NULL);
    } else {
      Map<String, JsonValue> a = new LinkedHashMap<>();
      a.put("mode", text(auth.mode()));
      a.put("from", text(auth.from()));
      Map<String, JsonValue> s = new LinkedHashMap<>();
      for (Map.Entry<String, String> entry : new TreeMap<>(auth.served()).entrySet()) {
        s.put(entry.getKey(), new JsonValue.ObjectValue(Map.of("from", text(entry.getValue()))));
      }
      a.put("served", new JsonValue.ObjectValue(s));
      out.put("auth", new JsonValue.ObjectValue(a));
    }
    if (maxBodyBytes == null) {
      out.put("maxBodyBytes", JsonValue.NullValue.NULL);
    } else {
      Map<String, JsonValue> m = new LinkedHashMap<>();
      m.put("value", JsonValue.NumberValue.of(maxBodyBytes.value()));
      m.put("from", text(maxBodyBytes.from()));
      out.put("maxBodyBytes", new JsonValue.ObjectValue(m));
    }
    out.put("callees", callees(callees));
    out.put("clients", callees(clients));
    return new JsonValue.ObjectValue(out);
  }

  private static JsonValue text(String value) {
    return new JsonValue.StringValue(value);
  }

  private static JsonValue texts(List<String> values) {
    List<JsonValue> out = new ArrayList<>();
    for (String value : values) {
      out.add(text(value));
    }
    return new JsonValue.ArrayValue(out);
  }

  private static JsonValue callees(Map<String, Callee> callees) {
    Map<String, JsonValue> out = new LinkedHashMap<>();
    for (Map.Entry<String, Callee> entry : new TreeMap<>(callees).entrySet()) {
      out.put(entry.getKey(), callee(entry.getValue()));
    }
    return new JsonValue.ObjectValue(out);
  }

  private static JsonValue callee(Callee callee) {
    Map<String, JsonValue> out = new LinkedHashMap<>();
    if (callee instanceof Callee.Local) {
      out.put("mode", text("local"));
      out.put("reason", text(((Callee.Local) callee).reason()));
    } else if (callee instanceof Callee.Function) {
      Callee.Function f = (Callee.Function) callee;
      out.put("mode", text("function"));
      out.put("url", text(f.url()));
      out.put("urlFrom", text(f.urlFrom()));
      out.put("timeoutMs", JsonValue.NumberValue.of(f.timeoutMs()));
    } else {
      Callee.Http h = (Callee.Http) callee;
      out.put("mode", text("http"));
      out.put("url", text(h.url()));
      out.put("urlFrom", text(h.urlFrom()));
      out.put("token", h.token() == null ? JsonValue.NullValue.NULL : new JsonValue.ObjectValue(Map.of("from", text(tokenFrom(h.token())))));
      out.put("timeoutMs", JsonValue.NumberValue.of(h.timeoutMs()));
    }
    return new JsonValue.ObjectValue(out);
  }

  /** A caller token's source as a snapshot writes it: a setting called {@code explicit} is {@code setting:explicit}. */
  static String tokenFrom(TokenSource source) {
    if (source instanceof TokenSource.Explicit) {
      return "explicit";
    }
    String name = ((TokenSource.Setting) source).name();
    return name.equals("explicit") ? "setting:explicit" : name;
  }
}
