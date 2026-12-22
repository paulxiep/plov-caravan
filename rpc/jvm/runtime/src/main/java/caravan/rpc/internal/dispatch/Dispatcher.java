package caravan.rpc.internal.dispatch;

import caravan.rpc.CallContext;
import caravan.rpc.internal.codec.CodecFault;
import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.internal.json.RequestEnvelope;
import caravan.rpc.internal.report.ReportQueue;
import caravan.rpc.internal.wire.Wire;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.Executor;
import java.util.function.BooleanSupplier;

/**
 * The serving side of Wire 2, apart from any HTTP library ({@code wire/wire-v2.md} §1, §4): health,
 * and the eight checks of a call in their order. It takes a {@link Head} (method, raw path, every
 * header value in arrival order, the HTTP layer's framing verdict) and a lazy bounded {@link Body},
 * and gives a {@link Response}: status, headers, bytes, and whether the body was left unread.
 *
 * <p>The body is asked for no earlier than step 6, and once, so no request refused at steps 1 to 5
 * has a byte of its body read by the dispatcher; whatever an HTTP layer has buffered on its own is
 * its business, and {@link Response#bodyBuffered()} reports it apart from {@link
 * Response#bodyRead()}. Every {@code 401} is the same bytes and headers, for a known interface and
 * an unknown one alike, and the credential is compared once, in constant time, whether or not a
 * token is configured. The provider is called at step 8 only: a refused request runs nothing.
 */
public final class Dispatcher {
  /** One header field as received. */
  public record Header(String name, String value) {
    public Header {
      Objects.requireNonNull(name, "name");
      Objects.requireNonNull(value, "value");
    }
  }

  /**
   * How the HTTP layer framed the body: {@code NONE} (no body), {@code LENGTH} ({@code length}
   * bytes, from {@code Content-Length}), {@code CHUNKED} (length unknown until read), or {@code
   * INVALID} (a {@code Content-Length} that does not parse, or repeated values that disagree).
   */
  public record Framing(Kind kind, long length) {
    public enum Kind {
      NONE,
      LENGTH,
      CHUNKED,
      INVALID
    }

    public static final Framing NONE = new Framing(Kind.NONE, 0);
    public static final Framing CHUNKED = new Framing(Kind.CHUNKED, -1);
    public static final Framing INVALID = new Framing(Kind.INVALID, -1);

    public static Framing length(long length) {
      return new Framing(Kind.LENGTH, length);
    }
  }

  /** A request's head: method, raw path (a query, if any, is not part of the route), headers in arrival order, framing. */
  public record Head(String method, String rawPath, List<Header> headers, Framing framing) {
    public Head {
      Objects.requireNonNull(method, "method");
      Objects.requireNonNull(rawPath, "rawPath");
      headers = List.copyOf(headers);
      Objects.requireNonNull(framing, "framing");
    }
  }

  /** A request's body, read lazily by the dispatcher. */
  public interface Body {
    /**
     * Reads the whole body, stopping as soon as it holds more than {@code limit} bytes: the bytes,
     * or null when the body is larger than {@code limit}. Called at most once, at step 6 at the
     * earliest.
     *
     * @throws Exception when the body cannot be read
     */
    byte[] read(long limit) throws Exception;

    /** How many bytes of the body the HTTP layer has taken in on its own, apart from what was asked for. */
    default long buffered() {
      return 0;
    }
  }

  /**
   * The answer: status, headers, body; how many body bytes the dispatcher received from {@link
   * Body#read} ({@code bodyRead}) and how many the HTTP layer reported having taken in ({@code
   * bodyBuffered}); and whether the body was left unread, wholly or in part.
   */
  public record Response(int status, List<Header> headers, byte[] body, long bodyRead, long bodyBuffered, boolean bodyLeftUnread) {
    public Response {
      headers = List.copyOf(headers);
    }

    /** The body as text. */
    public String text() {
      return new String(body, StandardCharsets.UTF_8);
    }
  }

  /** One served interface, as the dispatcher reaches it. */
  public interface Route {
    /** The interface's codec, its description included. */
    WagonCodec codec();

    /** Whether a provider is registered now. */
    boolean provided();

    /** Calls the provider registered now: the method's arguments, decoded, and the context. */
    CompletableFuture<Object> call(MethodCodec method, CallContext ctx, Object args);
  }

  /** A served interface and its own bearer token (null when it takes the shared one). */
  public record Served(Route route, String token) {}

  /** Receives what no caller is told: a provider's undeclared error, a fault of the SDK. */
  public interface Reporter {
    void report(Throwable error);
  }

  /**
   * What the dispatcher serves: the interfaces, the authentication mode ({@code bearer} or {@code
   * none}), the shared token (null when not selected), the body limit, whether the server is ready
   * (false while starting or draining), where reports go, and what runs the reporter ({@code
   * reports}). The reporter does not run on the response path: by default each report is handed to a
   * {@link ReportQueue} of the options' own, one thread started at the first report and gone when idle, so a reporter
   * that blocks delays no answer, only the reports after it. Those wait in order, as many as a {@link
   * ReportQueue} holds; the reporter is told once, by an {@link IllegalStateException}, how many were
   * lost in an overflow. {@code Runnable::run} is for a reporter that itself only queues what it has to
   * say, and for a test that wants the reports in hand when the answer is.
   */
  public record Options(List<Served> served, String auth, String sharedToken, long maxBodyBytes, BooleanSupplier ready, Reporter reporter, Executor reports) {
    public Options {
      served = List.copyOf(served);
      if (!auth.equals("bearer") && !auth.equals("none")) {
        throw new IllegalArgumentException("auth is bearer or none");
      }
      if (maxBodyBytes <= 0) {
        throw new IllegalArgumentException("maxBodyBytes is positive");
      }
      Objects.requireNonNull(ready, "ready");
      Objects.requireNonNull(reporter, "reporter");
      Objects.requireNonNull(reports, "reports");
    }

    /** These options with reports handed to a {@link ReportQueue} of their own. */
    public Options(List<Served> served, String auth, String sharedToken, long maxBodyBytes, BooleanSupplier ready, Reporter reporter) {
      this(served, auth, sharedToken, maxBodyBytes, ready, reporter, new ReportQueue(
          lost -> reporter.report(new IllegalStateException("caravan-rpc: " + lost + " reports were lost: the reporter took them too slowly"))));
    }

    /**
     * These options with another readiness and every other component kept, so a server that builds
     * more than one dispatcher from one set of options drops none of them.
     *
     * @param value whether the server is ready
     * @return new options
     */
    public Options withReady(BooleanSupplier value) {
      return new Options(served, auth, sharedToken, maxBodyBytes, value, reporter, reports);
    }
  }

  // ----- the wire -----


  /** The headers of every answer. */
  public static final List<Header> ANSWER_HEADERS = List.of(new Header("Content-Type", "application/json"), new Header(Wire.HEADER_VERSION, Wire.WIRE_VERSION));

  // Compared against when no token is configured, so that the comparison is made all the same.
  private static final byte[] DUMMY_TOKEN = "caravan-dummy-constant-time-token".getBytes(StandardCharsets.UTF_8);
  private static final String BEARER = "Bearer ";

  private record Entry(Route route, byte[] token) {}

  private final Options options;
  private final Map<String, Entry> routes = new LinkedHashMap<>();
  private final byte[] shared;

  public Dispatcher(Options options) {
    this.options = options;
    for (Served served : options.served()) {
      String name = served.route().codec().description().name();
      byte[] token = served.token() == null || served.token().isEmpty() ? null : served.token().getBytes(StandardCharsets.UTF_8);
      if (routes.put(name, new Entry(served.route(), token)) != null) {
        throw new IllegalArgumentException("caravan-rpc: " + name + " is served twice");
      }
    }
    this.shared = options.sharedToken() == null || options.sharedToken().isEmpty() ? null : options.sharedToken().getBytes(StandardCharsets.UTF_8);
  }

  private boolean ready() {
    if (!options.ready().getAsBoolean()) {
      return false;
    }
    for (Entry entry : routes.values()) {
      if (!entry.route().provided()) {
        return false;
      }
    }
    return true;
  }

  /**
   * Hands {@code error} to the host's reporter, once, through {@link Options#reports()}, so off the
   * response path. Whatever the reporter throws, an {@link Error} included, is dropped: a report
   * never changes the answer, is never retried, and never keeps the answer from being given.
   */
  private void report(Throwable error) {
    Runnable deliver = () -> {
      try {
        options.reporter().report(error);
      } catch (Throwable ignored) {
        // What a report does is the host's; it never changes the answer.
      }
    };
    try {
      options.reports().execute(deliver);
    } catch (Throwable ignored) {
      // An executor that refuses the report loses it; the answer stands.
    }
  }

  // ----- answers -----

  /** What has been done with the body so far. */
  private static final class Reading {
    final Body body;
    long read;
    boolean whole;

    Reading(Body body) {
      this.body = body;
    }
  }

  private static Response answer(int status, String payload, Reading reading) {
    long buffered;
    try {
      buffered = reading.body.buffered();
    } catch (RuntimeException e) {
      buffered = -1;
    }
    return new Response(status, ANSWER_HEADERS, payload.getBytes(StandardCharsets.UTF_8), reading.read, buffered, !reading.whole);
  }

  private static Response refusal(int status, String code, String message, String details, Reading reading) {
    if (JsonStrings.hasLoneSurrogate(code) || JsonStrings.hasLoneSurrogate(message)) {
      return answer(500, "{\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"invalid Unicode in error\"}}", reading);
    }
    StringBuilder out = new StringBuilder("{\"ok\":false,\"error\":{\"code\":");
    JsonStrings.appendQuoted(out, code);
    out.append(",\"message\":");
    JsonStrings.appendQuoted(out, message);
    if (details != null) {
      out.append(",\"details\":").append(details);
    }
    return answer(status, out.append("}}").toString(), reading);
  }

  private static Response refusal(int status, String code, String message, Reading reading) {
    return refusal(status, code, message, null, reading);
  }

  // ----- dispatch -----

  /**
   * Answers one request. Steps 1 to 7 run on the calling thread, the body read included; step 8
   * completes when the provider's stage does. The returned future never fails: a fault of the SDK
   * or of its host is a {@code 500 internal} for this request alone, and is reported.
   */
  public CompletableFuture<Response> dispatch(Head head, Body body) {
    Reading reading = new Reading(body);
    try {
      return dispatch(head, reading);
    } catch (RuntimeException | Error caught) {
      report(caught);
      return CompletableFuture.completedFuture(refusal(500, "internal", "the request could not be handled", reading));
    }
  }

  private CompletableFuture<Response> dispatch(Head head, Reading reading) {
    // A repeated field is joined with ", " as HTTP allows, and remembered: a repeated
    // Authorization fails authentication outright.
    Map<String, String> fields = new HashMap<>();
    Set<String> repeated = new HashSet<>();
    for (Header header : head.headers()) {
      String name = header.name().toLowerCase(Locale.ROOT);
      String before = fields.get(name);
      if (before != null) {
        repeated.add(name);
      }
      fields.put(name, before == null ? header.value() : before + ", " + header.value());
    }
    String method = head.method().toUpperCase(Locale.ROOT);
    int query = head.rawPath().indexOf('?');
    String path = query < 0 ? head.rawPath() : head.rawPath().substring(0, query);

    if (path.equals(Wire.HEALTH_PATH)) {
      if (!method.equals("GET")) {
        return done(refusal(405, "bad-request", "health endpoint requires GET", reading));
      }
      return done(ready() ? answer(200, "{\"ok\":true}", reading) : refusal(503, "unavailable", "server is unavailable", reading));
    }
    if (!path.startsWith(Wire.RPC_PREFIX)) {
      return done(refusal(404, "unknown-interface", "unknown rpc endpoint", reading));
    }
    // The route is parsed now and looked up only after step 2, so an unauthenticated caller learns no name.
    String[] parts = path.substring(Wire.RPC_PREFIX.length()).split("/", -1);
    boolean valid = parts.length == 2 && !parts[0].isEmpty() && !parts[1].isEmpty();
    Entry route = valid ? routes.get(parts[0]) : null;

    // Step 1: the wire version.
    if (!Wire.WIRE_VERSION.equals(fields.get(Wire.HEADER_VERSION.toLowerCase(Locale.ROOT)))) {
      return done(refusal(400, "unsupported-version", "expected " + Wire.HEADER_VERSION + ": " + Wire.WIRE_VERSION, reading));
    }

    // Step 2: authentication, one comparison whatever the request carries.
    if (options.auth().equals("bearer")) {
      String authorization = fields.getOrDefault("authorization", "");
      boolean bearer = authorization.startsWith(BEARER);
      byte[] expected = route != null && route.token() != null ? route.token() : shared;
      byte[] given = (bearer ? authorization.substring(BEARER.length()) : "").getBytes(StandardCharsets.UTF_8);
      boolean matches = MessageDigest.isEqual(given, expected != null ? expected : DUMMY_TOKEN);
      if (!(matches && bearer && expected != null && authorization.length() > BEARER.length()) || repeated.contains("authorization")) {
        return done(refusal(401, "unauthenticated", "missing or invalid bearer token", reading));
      }
    }

    // Step 3: readiness.
    if (!ready()) {
      return done(refusal(503, "unavailable", "server is unavailable", reading));
    }

    // Step 4: the interface and the method.
    if (route == null) {
      return done(refusal(404, "unknown-interface", "unknown interface", reading));
    }
    if (!method.equals("POST")) {
      return done(refusal(405, "bad-request", "rpc endpoint requires POST", reading));
    }
    WagonCodec codec = route.route().codec();
    MethodCodec target = codec.method(parts[1]);
    if (target == null) {
      return done(refusal(404, "unknown-method", "unknown method", reading));
    }

    // Step 5: the interface version.
    String mismatch = Wire.interfaceMismatch(fields.getOrDefault(Wire.HEADER_INTERFACE.toLowerCase(Locale.ROOT), ""), codec.description().name(),
        codec.description().version());
    if (mismatch != null) {
      return done(refusal(400, "interface-mismatch", mismatch, reading));
    }

    // Step 6: the body's size, then its media type and envelope.
    long limit = options.maxBodyBytes();
    String tooLarge = "request body exceeds limit of " + limit + " bytes";
    if (head.framing().kind() == Framing.Kind.INVALID) {
      return done(refusal(400, "bad-request", "invalid or conflicting Content-Length", reading));
    }
    if (head.framing().kind() == Framing.Kind.LENGTH && head.framing().length() > limit) {
      return done(refusal(413, "payload-too-large", tooLarge, reading));
    }
    byte[] bytes;
    if (head.framing().kind() == Framing.Kind.NONE) {
      bytes = new byte[0];
      reading.whole = true;
    } else {
      try {
        bytes = reading.body.read(limit);
      } catch (Exception failed) {
        return done(refusal(400, "bad-request", "failed to read request body", reading));
      }
      if (bytes != null) {
        reading.read = bytes.length;
        reading.whole = true;
      } else {
        reading.read = limit + 1;
      }
    }
    if (bytes == null || bytes.length > limit) {
      reading.whole = false;
      return done(refusal(413, "payload-too-large", tooLarge, reading));
    }
    if (!Wire.isJsonMediaType(fields.get("content-type"))) {
      return done(refusal(400, "bad-request", "Content-Type must be application/json", reading));
    }
    RequestEnvelope.Outcome envelope = RequestEnvelope.read(bytes);
    if (envelope instanceof RequestEnvelope.Refused) {
      RequestEnvelope.Refused refused = (RequestEnvelope.Refused) envelope;
      if (refused.step() == RequestEnvelope.Step.BODY) {
        return done(refusal(400, "bad-request", "invalid JSON request body: " + refused.reason() + " at byte " + refused.offset(), reading));
      }
      return done(refusal(400, "bad-argument", refused.reason() + " at byte " + refused.offset(), reading));
    }

    // Step 7: the arguments.
    Object args;
    try {
      args = target.decodeArguments(((RequestEnvelope.Arguments) envelope).args());
    } catch (CodecFault fault) {
      return done(refusal(400, "bad-argument", fault.getMessage(), reading));
    }

    // Step 8: the call, with the request's trace context in its context.
    CallContext ctx = CallContext.background().withTrace(fields.getOrDefault("traceparent", ""), fields.getOrDefault("tracestate", ""));
    CompletableFuture<Object> call;
    try {
      call = route.route().call(target, ctx, args);
    } catch (RuntimeException | Error thrown) {
      call = CompletableFuture.failedFuture(thrown);
    }
    return call.handle((result, failure) -> {
      // Every outcome is classified in one place; see ProviderOutcomes for the table. The report
      // is made after the answer is chosen, outside the guard, so it happens at most once.
      ProviderOutcomes.Answer outcome;
      try {
        outcome = ProviderOutcomes.classify(codec, target, result, failure);
      } catch (RuntimeException | Error caught) {
        report(caught);
        return refusal(500, "internal", "the request could not be handled", reading);
      }
      if (outcome.report() != null) {
        report(outcome.report());
      }
      return answer(outcome.status(), outcome.body(), reading);
    });
  }

  private static CompletableFuture<Response> done(Response response) {
    return CompletableFuture.completedFuture(response);
  }
}
