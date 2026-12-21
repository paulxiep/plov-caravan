package caravan.rpc.internal.codec;

import caravan.rpc.CallContext;
import caravan.rpc.Opt;
import caravan.rpc.description.Method;
import caravan.rpc.internal.codec.CodecFault.Path;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonStrings;
import java.lang.invoke.MethodHandle;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.CompletableFuture;

/**
 * What a call of one method reads and writes: its arguments as the generated {@code
 * <Method>Args} record holds them, both ways; its result; the declared errors it lists; and the
 * caller view's method that makes the call in process.
 */
public final class MethodCodec {
  private final String interfaceName;
  private final Method method;
  private final List<ParamCodec> params;
  private final Map<String, Integer> byWire = new HashMap<>();
  private final Invoke.Maker argsConstructor;
  private final ValueCodec result;
  private final MethodHandle view;
  private final Set<String> errors;

  /**
   * One parameter: its wire name; whether it has a default (its component is then an {@link
   * Opt}); whether its type allows {@code null}; its codec; and its record accessor.
   */
  record ParamCodec(String wire, boolean optional, boolean nullable, ValueCodec codec, MethodHandle accessor) {}

  MethodCodec(String interfaceName, Method method, List<ParamCodec> params, Invoke.Maker argsConstructor, ValueCodec result, MethodHandle view) {
    this.interfaceName = interfaceName;
    this.method = method;
    this.params = List.copyOf(params);
    for (int i = 0; i < params.size(); i++) {
      byWire.put(params.get(i).wire(), i);
    }
    this.argsConstructor = argsConstructor;
    this.result = result;
    this.view = view;
    this.errors = Set.copyOf(method.errors());
  }

  /** The method's name on the wire. */
  public String name() {
    return method.name();
  }

  /** {@code <Interface>.<method>}, as messages name the call. */
  public String what() {
    return interfaceName + "." + method.name();
  }

  /** Whether the method returns a value. */
  public boolean returns() {
    return result != null;
  }

  /** Whether the method lists the declared error {@code code}. */
  public boolean lists(String code) {
    return errors.contains(code);
  }

  /**
   * The request body for {@code args}, a {@code <Method>Args} record: {@code {"args": {…}}} with
   * every argument given and an optional one left out when it is {@link Opt#absent()}. The values
   * are read now, so a list, map or byte array changed afterwards changes nothing sent.
   *
   * @throws CodecFault when an argument does not fit its type
   */
  public byte[] encodeRequest(Object args) {
    StringBuilder out = new StringBuilder("{\"args\":{");
    boolean first = true;
    for (ParamCodec param : params) {
      Object value = Invoke.get(param.accessor(), args);
      Path at = Path.child(null, param.wire());
      if (param.optional()) {
        if (!(value instanceof Opt)) {
          throw ValueCodec.fault(at, "an optional argument is an Opt, not " + ValueCodec.kindOf(value));
        }
        Opt<?> opt = (Opt<?>) value;
        if (!opt.isPresent()) {
          continue;
        }
        value = opt.get();
      }
      if (!first) {
        out.append(',');
      }
      first = false;
      JsonStrings.appendQuoted(out, param.wire());
      out.append(':');
      param.codec().encode(value, out, at, 3);
    }
    out.append("}}");
    return out.toString().getBytes(StandardCharsets.UTF_8);
  }

  /**
   * The {@code <Method>Args} record of a request's {@code "args"} object, by wire names: an
   * argument left out is {@link Opt#absent()} when it has a default, and refused when it has none.
   *
   * @throws CodecFault for an unknown or missing argument, or one that does not fit its type
   */
  public Object decodeArguments(JsonNode.ObjectNode args) {
    Map<String, JsonNode> given = ValueCodec.members(args, null);
    for (String name : given.keySet()) {
      if (!byWire.containsKey(name)) {
        throw ValueCodec.fault(null, "unknown argument " + JsonStrings.quote(name));
      }
    }
    Object[] values = new Object[params.size()];
    for (int i = 0; i < values.length; i++) {
      ParamCodec param = params.get(i);
      JsonNode node = given.get(param.wire());
      Path at = Path.child(null, param.wire());
      if (node == null) {
        if (!param.optional()) {
          throw ValueCodec.fault(at, "a required argument is missing");
        }
        values[i] = Opt.absent();
        continue;
      }
      Object value = param.codec().decode(node, at);
      values[i] = param.optional() ? Opt.of(value) : value;
    }
    return argsConstructor.make(values);
  }

  /**
   * The result as JSON text: {@code null} for a method that returns nothing, whose result must be
   * {@code null} in code too.
   *
   * @throws CodecFault when the result does not fit its type, a value given for a method that
   *     returns nothing included
   */
  public String encodeResult(Object value) {
    if (result == null) {
      if (value != null) {
        throw ValueCodec.fault(Path.child(null, "result"), "a method that returns nothing has the result null, not " + ValueCodec.kindOf(value));
      }
      return "null";
    }
    StringBuilder out = new StringBuilder();
    result.encode(value, out, Path.child(null, "result"), 2);
    return out.toString();
  }

  /**
   * The result as code receives it: null for a method that returns nothing, whose result must be
   * {@code null} on the wire.
   *
   * @throws CodecFault when the result does not fit its type
   */
  public Object decodeResult(JsonNode node) {
    if (result != null) {
      return result.decode(node, Path.child(null, "result"));
    }
    if (!(node instanceof JsonNode.LiteralNode) || ((JsonNode.LiteralNode) node).literal() != JsonNode.Literal.NULL) {
      throw ValueCodec.fault(Path.child(null, "result"), "a method that returns nothing has the result null");
    }
    return null;
  }

  /**
   * Calls the method on {@code callerView}, the generated interface's caller view, with {@code
   * args}: what a provider binding's view does in process (defaults applied, the provider called).
   */
  @SuppressWarnings("unchecked")
  public CompletableFuture<Object> call(Object callerView, CallContext ctx, Object args) {
    Object future;
    try {
      future = view.invokeExact(callerView, ctx, args);
    } catch (RuntimeException | Error e) {
      throw e;
    } catch (Throwable e) {
      throw new IllegalStateException(e);
    }
    return (CompletableFuture<Object>) future;
  }
}
