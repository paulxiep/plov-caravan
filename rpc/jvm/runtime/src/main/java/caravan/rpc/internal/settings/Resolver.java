package caravan.rpc.internal.settings;

import caravan.rpc.internal.settings.Snapshot.Callee;
import caravan.rpc.internal.settings.Snapshot.TokenSource;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Pattern;

/**
 * The pure resolver of {@code wire/startup-v2.md} §4: one set of inputs gives a {@link Snapshot}
 * or a {@link Refusal}. It reads no environment, opens nothing and keeps nothing; the runtime
 * gathers the inputs and acts on the result.
 *
 * <p>The checks run in the contract's order and the first that fails refuses, naming every
 * setting or interface that fails it, sorted and without repeats. A snapshot or a refusal holds
 * names only, never the value of a setting or of a token.
 */
public final class Resolver {
  private Resolver() {}

  /** The refusal codes of §11, in the order of §4.3. */
  public static final List<String> REFUSAL_CODES = List.of(
      "role-invalid",
      "setting-collision",
      "peers-invalid",
      "indirection-unset",
      "auth-invalid",
      "auth-provider-on-http",
      "bind-invalid",
      "bind-missing",
      "bind-conflict",
      "body-limit-invalid",
      "no-provider",
      "token-missing",
      "token-invalid",
      "type-unsupported",
      "description-invalid",
      "description-mismatch",
      "signals-unavailable");

  /** Where the process entered: as a process, or through a function adapter. */
  public enum Runtime {
    PROCESS,
    FUNCTION
  }

  /** {@code CLIENT}: the caller checks, at each client. {@code SERVE}: the serving checks, when serving begins. */
  public enum Phase {
    CLIENT,
    SERVE
  }

  /** A known wagon: its interface, whether it has a provider, and its version (null when undescribed). */
  public record Registration(String name, boolean provided, String version) {
    public Registration {
      Objects.requireNonNull(name, "name");
    }
  }

  /** Arguments in code for one client; null where not given. */
  public record ClientArguments(String url, String token, Long timeoutMs) {
    public static final ClientArguments NONE = new ClientArguments(null, null, null);
  }

  /** Serving asked for in code: the interfaces (none: the role's), the listen port and host, the body limit; null where not given. */
  public record ServeArguments(List<String> interfaces, Integer port, String host, Long maxBodyBytes) {
    public ServeArguments {
      interfaces = interfaces == null ? List.of() : List.copyOf(interfaces);
    }
  }

  /** A mount: the interfaces it serves (none: the role's). */
  public record MountArguments(List<String> interfaces) {
    public MountArguments {
      interfaces = interfaces == null ? List.of() : List.copyOf(interfaces);
    }
  }

  /**
   * One resolve: the settings read once; the runtime and phase; every known wagon; the explicit
   * clients (by interface) and at most one of serve and mount; and, in phase client only, what
   * the process serves now ({@code serving}), null before serving has begun.
   */
  public record Input(Map<String, String> settings, Runtime runtime, Phase phase, List<Registration> registrations, Map<String, ClientArguments> clients,
      ServeArguments serve, MountArguments mount, List<String> serving) {
    public Input {
      Objects.requireNonNull(settings, "settings");
      Objects.requireNonNull(runtime, "runtime");
      Objects.requireNonNull(phase, "phase");
      registrations = List.copyOf(registrations);
      clients = clients == null ? Map.of() : Collections.unmodifiableMap(new LinkedHashMap<>(clients));
      serving = serving == null ? null : List.copyOf(serving);
    }
  }

  /** A refusal: its code and the settings or interfaces it names, sorted, without repeats. */
  public record Refusal(String code, List<String> names) {
    public Refusal {
      names = List.copyOf(new TreeSet<>(names));
    }

    /** The one line a process writes before it exits (§9.3). */
    public String line() {
      return "caravan-rpc: refused: " + code + ": " + String.join(",", names);
    }
  }

  /** What a resolve gives: a snapshot, or a refusal. */
  public sealed interface Resolution {}

  /** The checks passed. */
  public record Resolved(Snapshot snapshot) implements Resolution {}

  /** A check refused. */
  public record Refused(Refusal refusal) implements Resolution {}

  // ----- settings -----

  public static final String ROLE = "CARAVAN_RPC_ROLE";
  private static final String PEERS = "CARAVAN_RPC_PEERS";
  private static final String PEER_PREFIX = "CARAVAN_RPC_PEER_";
  private static final String TOKEN_PREFIX = "CARAVAN_RPC_TOKEN_";
  /** The callers' and servers' shared credential. */
  public static final String SHARED_SECRET = "CARAVAN_RPC_SHARED_SECRET";
  private static final String AUTH = "CARAVAN_RPC_AUTH";
  private static final String PORT = "PORT";
  private static final String BIND_ADDR = "CARAVAN_RPC_BIND_ADDR";
  private static final String MAX_BODY_BYTES = "CARAVAN_RPC_MAX_BODY_BYTES";

  private static final String DEFAULT_HOST = "0.0.0.0";
  private static final int DEFAULT_PORT = 8080;
  /** The body limit when nothing sets one: 4 MiB. */
  public static final long DEFAULT_MAX_BODY_BYTES = 4L * 1024 * 1024;
  /** A caller's deadline when nothing sets one: 30 s. */
  public static final long DEFAULT_TIMEOUT_MS = 30000;

  /** How a refusal names the explicit {@code token} argument. */
  private static final String TOKEN_ARGUMENT = "token";

  private static final Pattern INTERFACE_NAME = Pattern.compile("[A-Z][A-Za-z0-9]*");
  private static final Pattern POSITIVE_INTEGER = Pattern.compile("[1-9][0-9]*");

  /** Whether {@code value} keeps Caravan's credential grammar (§7.4): the code points 0x21 to 0x7E, at least one. */
  public static boolean isCredential(String value) {
    if (value.isEmpty()) {
      return false;
    }
    for (int i = 0; i < value.length(); i++) {
      char c = value.charAt(i);
      if (c < 0x21 || c > 0x7e) {
        return false;
      }
    }
    return true;
  }

  /** A setting's value; an empty one is the same as an unset one. */
  private static String read(Map<String, String> settings, String name) {
    if (name == null) {
      return null;
    }
    String value = settings.get(name);
    return value == null || value.isEmpty() ? null : value;
  }

  // ----- names -----

  private static boolean upper(char c) {
    return c >= 'A' && c <= 'Z';
  }

  private static boolean lower(char c) {
    return c >= 'a' && c <= 'z';
  }

  private static boolean digit(char c) {
    return c >= '0' && c <= '9';
  }

  /** Acronym-aware ASCII upper snake case (§2): {@code LLMExtraction} is {@code LLM_EXTRACTION}. */
  public static String settingSuffix(String name) {
    StringBuilder out = new StringBuilder();
    for (int i = 0; i < name.length(); i++) {
      char c = name.charAt(i);
      char before = i > 0 ? name.charAt(i - 1) : 0;
      char after = i + 1 < name.length() ? name.charAt(i + 1) : 0;
      boolean breaks = upper(c) && i > 0 && (lower(before) || digit(before) || (upper(before) && lower(after)));
      if (breaks) {
        out.append('_');
      }
      out.append(lower(c) ? (char) (c - 'a' + 'A') : c);
    }
    return out.toString();
  }

  /** The setting that names {@code name}'s peer address. */
  public static String peerSetting(String name) {
    return PEER_PREFIX + settingSuffix(name);
  }

  // ----- the role -----

  private static Snapshot.Role parseRole(String raw) {
    if (raw == null) {
      return new Snapshot.Role("none", List.of());
    }
    String[][] prefixes = {{"main+serve:", "main+serve"}, {"serve:", "serve"}, {"peer-", "serve"}};
    for (String[] prefix : prefixes) {
      if (!raw.startsWith(prefix[0])) {
        continue;
      }
      List<String> names = List.of(raw.substring(prefix[0].length()).split(",", -1));
      boolean ok = new LinkedHashSet<>(names).size() == names.size();
      for (String name : names) {
        ok &= INTERFACE_NAME.matcher(name).matches();
      }
      return ok && (!prefix[0].equals("peer-") || names.size() == 1) ? new Snapshot.Role(prefix[1], names) : null;
    }
    return null;
  }

  // ----- refusals -----

  private static final class Refuse extends RuntimeException {
    private static final long serialVersionUID = 1L;

    final transient Refusal refusal;

    Refuse(String code, List<String> names) {
      super(code, null, false, false);
      this.refusal = new Refusal(code, names);
    }
  }

  // ----- callees -----

  private record Known(String name, String suffix, boolean provided) {}

  /** What the callee lookups share. */
  private record Lookup(Map<String, String> settings, Map<String, PeerTable.Entry> table, Set<String> self, Map<String, String> direct) {}

  /** The caller's token order, below an explicit argument (§7.2). */
  private static TokenSource callerToken(Lookup lookup, Known wagon) {
    PeerTable.Entry entry = lookup.table().get(wagon.name());
    String[] candidates = {TOKEN_PREFIX + wagon.suffix(), entry == null ? null : entry.tokenSetting(), SHARED_SECRET};
    for (String setting : candidates) {
      if (setting != null && read(lookup.settings(), setting) != null) {
        return new TokenSource.Setting(setting);
      }
    }
    return null;
  }

  private static long timeoutOf(PeerTable.Entry entry) {
    return entry == null || entry.timeoutMs() == null ? DEFAULT_TIMEOUT_MS : entry.timeoutMs();
  }

  // The callee of a plain client: the lookup order of §8.
  private static Callee calleeOf(Lookup lookup, Known wagon) {
    PeerTable.Entry entry = lookup.table().get(wagon.name());
    long timeoutMs = timeoutOf(entry);
    String direct = lookup.direct().get(wagon.name());
    if (lookup.self().contains(wagon.name())) {
      return new Callee.Local("self");
    }
    if (direct != null) {
      return new Callee.Http(direct, PEER_PREFIX + wagon.suffix(), callerToken(lookup, wagon), timeoutMs);
    }
    if (entry == null) {
      return new Callee.Local("unset");
    }
    if (entry.mode() == PeerTable.Mode.INPROC) {
      return new Callee.Local("inproc");
    }
    // Checks 3 and 4 have refused an address setting that is unset or invalid.
    String url = entry.url() != null ? entry.url() : read(lookup.settings(), entry.urlSetting());
    if (url == null) {
      throw new IllegalStateException("a table entry without an address passed the checks");
    }
    String from = entry.url() == null ? entry.urlSetting() : PEERS;
    if (entry.mode() == PeerTable.Mode.FUNCTION) {
      return new Callee.Function(url, from, timeoutMs);
    }
    return new Callee.Http(url, from, callerToken(lookup, wagon), timeoutMs);
  }

  // An explicit client wins over the settings for its own object only.
  private static Callee explicitCallee(Lookup lookup, Known wagon, Callee base, ClientArguments args) {
    TokenSource token = args.token() == null ? null : new TokenSource.Explicit();
    if (args.url() != null) {
      // An explicit address wins over every setting, self-dispatch included.
      return new Callee.Http(args.url(), "explicit", token != null ? token : callerToken(lookup, wagon),
          args.timeoutMs() != null ? args.timeoutMs() : timeoutOf(lookup.table().get(wagon.name())));
    }
    if (base instanceof Callee.Local) {
      return base;
    }
    if (base instanceof Callee.Function) {
      Callee.Function f = (Callee.Function) base;
      return new Callee.Function(f.url(), f.urlFrom(), args.timeoutMs() != null ? args.timeoutMs() : f.timeoutMs());
    }
    Callee.Http h = (Callee.Http) base;
    return new Callee.Http(h.url(), h.urlFrom(), token != null ? token : h.token(), args.timeoutMs() != null ? args.timeoutMs() : h.timeoutMs());
  }

  // ----- check 13 -----

  /** The selected, non-empty bearer credentials outside the grammar, by the name a refusal gives them. */
  private static List<String> malformedCredentials(Map<String, String> settings, Map<String, ClientArguments> explicit, Map<String, Callee> clients,
      Map<String, String> served) {
    List<String> bad = new ArrayList<>();
    for (Map.Entry<String, Callee> entry : clients.entrySet()) {
      if (!(entry.getValue() instanceof Callee.Http) || ((Callee.Http) entry.getValue()).token() == null) {
        continue;
      }
      TokenSource token = ((Callee.Http) entry.getValue()).token();
      if (token instanceof TokenSource.Explicit) {
        check(bad, explicit.get(entry.getKey()).token(), TOKEN_ARGUMENT);
      } else {
        String setting = ((TokenSource.Setting) token).name();
        check(bad, read(settings, setting), setting);
      }
    }
    for (String setting : served.values()) {
      check(bad, read(settings, setting), setting);
    }
    return bad;
  }

  private static void check(List<String> bad, String value, String name) {
    if (value != null && !value.isEmpty() && !isCredential(value)) {
      bad.add(name);
    }
  }

  // ----- serving -----

  private static Snapshot.Bind bindOf(Map<String, String> settings, Snapshot.Role role, ServeArguments serve, boolean explicitServe) {
    String port = read(settings, PORT);
    String address = read(settings, BIND_ADDR);
    int parsedPort = port == null ? -1 : Addresses.parsePort(port);
    Addresses.BindAddress parsedAddress = address == null ? null : Addresses.parseBindAddress(address);
    // Every listen setting that is set must parse, even one a higher input overrides.
    List<String> invalid = new ArrayList<>();
    if (port != null && parsedPort < 0) {
      invalid.add(PORT);
    }
    if (address != null && parsedAddress == null) {
      invalid.add(BIND_ADDR);
    }
    if (!invalid.isEmpty()) {
      throw new Refuse("bind-invalid", invalid);
    }
    if (!explicitServe && role.kind().equals("main+serve")) {
      if (parsedAddress == null) {
        throw new Refuse("bind-missing", List.of(BIND_ADDR));
      }
      if (parsedPort >= 0 && parsedAddress.port() == parsedPort) {
        throw new Refuse("bind-conflict", List.of(BIND_ADDR, PORT));
      }
      return new Snapshot.Bind(parsedAddress.host(), parsedAddress.port(), BIND_ADDR);
    }
    String host = serve == null || serve.host() == null || serve.host().isEmpty() ? null : serve.host();
    if (serve != null && serve.port() != null) {
      return new Snapshot.Bind(host != null ? host : DEFAULT_HOST, serve.port(), "explicit");
    }
    // An explicit host alone keeps the host; the port follows the order.
    if (parsedPort >= 0) {
      return new Snapshot.Bind(host != null ? host : DEFAULT_HOST, parsedPort, PORT);
    }
    if (parsedAddress != null) {
      return new Snapshot.Bind(host != null ? host : parsedAddress.host(), parsedAddress.port(), BIND_ADDR);
    }
    return new Snapshot.Bind(host != null ? host : DEFAULT_HOST, DEFAULT_PORT, "default");
  }

  private static Snapshot.BodyLimit bodyLimitOf(Map<String, String> settings, ServeArguments serve) {
    String raw = read(settings, MAX_BODY_BYTES);
    if (raw != null && !POSITIVE_INTEGER.matcher(raw).matches()) {
      throw new Refuse("body-limit-invalid", List.of(MAX_BODY_BYTES));
    }
    if (serve != null && serve.maxBodyBytes() != null) {
      return new Snapshot.BodyLimit(serve.maxBodyBytes(), "explicit");
    }
    if (raw == null) {
      return new Snapshot.BodyLimit(DEFAULT_MAX_BODY_BYTES, "default");
    }
    // A limit above what a long counts limits nothing a long can count.
    return new Snapshot.BodyLimit(raw.length() > 18 ? Long.MAX_VALUE : Long.parseLong(raw), MAX_BODY_BYTES);
  }

  private static String[] authModeOf(Map<String, String> settings, Runtime runtime) {
    String raw = read(settings, AUTH);
    String mode = raw == null ? null : (raw.equals("bearer") || raw.equals("none") || raw.equals("provider") ? raw : null);
    if (raw != null && mode == null) {
      throw new Refuse("auth-invalid", List.of(AUTH));
    }
    String chosen = mode != null ? mode : runtime == Runtime.FUNCTION ? "provider" : "bearer";
    if (chosen.equals("provider") && runtime != Runtime.FUNCTION) {
      throw new Refuse("auth-provider-on-http", List.of(AUTH));
    }
    return new String[] {chosen, mode == null ? "default" : AUTH};
  }

  // ----- resolution -----

  /** Resolves {@code input}: a snapshot, or the first check's refusal. */
  public static Resolution resolve(Input input) {
    try {
      return new Resolved(resolveOrRefuse(input));
    } catch (Refuse refused) {
      return new Refused(refused.refusal);
    }
  }

  private static Snapshot resolveOrRefuse(Input input) {
    Map<String, String> settings = input.settings();
    if (input.serve() != null && input.mount() != null) {
      throw new IllegalArgumentException("serve and mount are exclusive");
    }
    if (input.serving() != null && input.phase() != Phase.CLIENT) {
      throw new IllegalArgumentException("serving is an input of phase client only");
    }
    boolean servePhase = input.phase() == Phase.SERVE;

    // 2 reads the wagons first: two registrations of one name are two wagons.
    Map<String, Known> known = new LinkedHashMap<>();
    List<String> repeated = new ArrayList<>();
    for (Registration registration : input.registrations()) {
      if (known.containsKey(registration.name())) {
        repeated.add(registration.name());
      } else {
        known.put(registration.name(), new Known(registration.name(), settingSuffix(registration.name()), registration.provided()));
      }
    }

    // 1. role-invalid
    Snapshot.Role role = parseRole(read(settings, ROLE));
    if (role == null) {
      throw new Refuse("role-invalid", List.of(ROLE));
    }

    // What this process serves, and so calls in process. Serving asked for in code, or by a
    // function adapter, with no interfaces takes the role's; none at all is a role refusal.
    boolean requested = servePhase && (input.serve() != null || input.mount() != null);
    boolean mounted = servePhase && input.mount() != null;
    List<String> named = !requested ? List.of() : input.serve() != null ? input.serve().interfaces() : input.mount().interfaces();
    List<String> served = !servePhase ? List.of() : !named.isEmpty() ? named : role.interfaces();
    if (requested && served.isEmpty()) {
      throw new Refuse("role-invalid", List.of(ROLE));
    }
    // Once serving has begun the active set says what is local; before it a process's role does,
    // except under a function adapter, which serves its own interface and no other.
    Set<String> self = new LinkedHashSet<>(servePhase
        ? served
        : input.serving() != null ? input.serving() : input.runtime() == Runtime.PROCESS ? role.interfaces() : List.of());

    // 2. setting-collision
    Map<String, List<String>> bySuffix = new LinkedHashMap<>();
    for (Known wagon : known.values()) {
      bySuffix.computeIfAbsent(wagon.suffix(), s -> new ArrayList<>()).add(wagon.name());
    }
    List<String> colliding = new ArrayList<>(repeated);
    for (List<String> names : bySuffix.values()) {
      if (names.size() > 1) {
        colliding.addAll(names);
      }
    }
    if (!colliding.isEmpty()) {
      throw new Refuse("setting-collision", colliding);
    }

    // 3. peers-invalid
    String peers = read(settings, PEERS);
    Map<String, PeerTable.Entry> parsedTable = peers == null ? Map.of() : PeerTable.parse(peers);
    Map<String, PeerTable.Entry> table = parsedTable == null ? Map.of() : parsedTable;
    List<String> invalidPeers = new ArrayList<>();
    if (parsedTable == null) {
      invalidPeers.add(PEERS);
    }
    Map<String, String> direct = new LinkedHashMap<>();
    for (Known wagon : known.values()) {
      String setting = PEER_PREFIX + wagon.suffix();
      String value = read(settings, setting);
      if (value == null) {
        continue;
      }
      if (Addresses.parseBaseAddress(value) == null) {
        invalidPeers.add(setting);
      } else {
        direct.put(wagon.name(), value);
      }
    }
    for (String name : known.keySet()) {
      PeerTable.Entry entry = table.get(name);
      String urlSetting = entry == null ? null : entry.urlSetting();
      String target = urlSetting == null || self.contains(name) ? null : read(settings, urlSetting);
      if (target != null && Addresses.parseBaseAddress(target) == null) {
        invalidPeers.add(urlSetting);
      }
    }
    if (!invalidPeers.isEmpty()) {
      throw new Refuse("peers-invalid", invalidPeers);
    }

    // 4. indirection-unset
    List<String> unset = new ArrayList<>();
    for (String name : known.keySet()) {
      PeerTable.Entry entry = table.get(name);
      if (self.contains(name) || entry == null) {
        continue;
      }
      for (String setting : new String[] {entry.urlSetting(), entry.tokenSetting()}) {
        if (setting != null && read(settings, setting) == null) {
          unset.add(setting);
        }
      }
    }
    if (!unset.isEmpty()) {
      throw new Refuse("indirection-unset", unset);
    }

    Lookup lookup = new Lookup(settings, table, self, direct);
    Map<String, Callee> callees = new LinkedHashMap<>();
    for (Known wagon : known.values()) {
      callees.put(wagon.name(), calleeOf(lookup, wagon));
    }
    Map<String, Callee> clients = new LinkedHashMap<>();
    for (Map.Entry<String, ClientArguments> entry : input.clients().entrySet()) {
      Known wagon = known.get(entry.getKey());
      if (wagon == null) {
        throw new IllegalArgumentException("an explicit client for an interface that is not known: " + entry.getKey());
      }
      clients.put(entry.getKey(), explicitCallee(lookup, wagon, callees.get(entry.getKey()), entry.getValue()));
    }

    if (served.isEmpty()) {
      // 13. token-invalid, for the clients being built
      List<String> bad = malformedCredentials(settings, input.clients(), clients, Map.of());
      if (!bad.isEmpty()) {
        throw new Refuse("token-invalid", bad);
      }
      return new Snapshot(role, List.of(), null, null, null, callees, clients);
    }

    // 5. auth-invalid, 6. auth-provider-on-http
    String[] auth = authModeOf(settings, input.runtime());

    // 7. bind-invalid, 8. bind-missing, 9. bind-conflict: a standalone listener only
    Snapshot.Bind bind = input.runtime() == Runtime.PROCESS && !mounted ? bindOf(settings, role, input.serve(), requested) : null;

    // 10. body-limit-invalid
    Snapshot.BodyLimit maxBodyBytes = bodyLimitOf(settings, input.serve());

    // 11. no-provider
    List<String> unprovided = new ArrayList<>();
    for (String name : served) {
      Known wagon = known.get(name);
      if (wagon == null || !wagon.provided()) {
        unprovided.add(name);
      }
    }
    if (!unprovided.isEmpty()) {
      throw new Refuse("no-provider", unprovided);
    }

    // 12. token-missing: a server never reads a peer entry's tokenSetting
    Map<String, String> tokens = new LinkedHashMap<>();
    if (auth[0].equals("bearer")) {
      List<String> missing = new ArrayList<>();
      for (String name : served) {
        Known wagon = known.get(name);
        String own = TOKEN_PREFIX + wagon.suffix();
        String setting = read(settings, own) != null ? own : read(settings, SHARED_SECRET) != null ? SHARED_SECRET : null;
        if (setting == null) {
          missing.add(name);
        } else {
          tokens.put(name, setting);
        }
      }
      if (!missing.isEmpty()) {
        throw new Refuse("token-missing", missing);
      }
    }

    // 13. token-invalid, for the clients being built and each served token
    List<String> bad = malformedCredentials(settings, input.clients(), clients, tokens);
    if (!bad.isEmpty()) {
      throw new Refuse("token-invalid", bad);
    }

    return new Snapshot(role, List.copyOf(new TreeSet<>(served)), bind, new Snapshot.Auth(auth[0], auth[1], tokens), maxBodyBytes, callees, clients);
  }
}
